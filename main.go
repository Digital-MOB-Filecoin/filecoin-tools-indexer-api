package main

import (
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/ipfs/go-cid"
	_ "github.com/mattn/go-sqlite3"
	"github.com/multiformats/go-multihash"
)

func main() {
	dbPath := "./data/data.sqlite"
	if v := os.Getenv("DB_PATH"); v != "" {
		dbPath = v
	}

	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		log.Fatalf("open db: %v", err)
	}
	defer db.Close()

	if err := db.Ping(); err != nil {
		log.Fatalf("ping db: %v", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /types", handleTypes(db))
	mux.HandleFunc("GET /sectors/recent", handleRecentSectors(db))
	mux.HandleFunc("GET /sectors/by-piece/{piece_cid}", handleSectorsByPieceCID(db))
	mux.HandleFunc("GET /providers/{provider_id}/sectors", handleSectorsByProvider(db))
	mux.HandleFunc("GET /providers/{provider_id}/sectors/{sector_id}", handleSectorByProviderAndID(db))
	mux.HandleFunc("GET /sectors/by-piece/{piece_cid}/providers/{provider_id}/{sector_id}", handleSectorByProviderIDAndPiece(db))

	addr := ":8080"
	if v := os.Getenv("ADDR"); v != "" {
		addr = v
	}
	log.Printf("listening on %s", addr)
	log.Fatal(http.ListenAndServe(addr, corsMiddleware(mux)))
}

func handleTypes(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		var out Types

		rows, err := db.QueryContext(ctx, `SELECT actor_type_id, label FROM list_actor_types`)
		if err != nil {
			internalErr(w, "query list_actor_types failed", err)
			return
		}
		defer rows.Close()
		out.ActorTypes = make([]ListActorType, 0)
		for rows.Next() {
			var t ListActorType
			if err := rows.Scan(&t.ActorTypeID, &t.Label); err != nil {
				internalErr(w, "scan list_actor_types failed", err)
				return
			}
			out.ActorTypes = append(out.ActorTypes, t)
		}
		if err := rows.Err(); err != nil {
			internalErr(w, "rows list_actor_types error", err)
			return
		}
		rows.Close()

		rows, err = db.QueryContext(ctx, `SELECT actor_type_id, code_hash, singleton_state FROM curstate_actor_types`)
		if err != nil {
			internalErr(w, "query curstate_actor_types failed", err)
			return
		}
		defer rows.Close()
		out.CurstateActorTypes = make([]CurstateActorType, 0)
		for rows.Next() {
			var t CurstateActorType
			var singletonState sql.NullString
			if err := rows.Scan(&t.ActorTypeID, &t.CodeHash, &singletonState); err != nil {
				internalErr(w, "scan curstate_actor_types failed", err)
				return
			}
			if singletonState.Valid {
				raw := json.RawMessage(singletonState.String)
				t.SingletonState = &raw
			}
			out.CurstateActorTypes = append(out.CurstateActorTypes, t)
		}
		if err := rows.Err(); err != nil {
			internalErr(w, "rows curstate_actor_types error", err)
			return
		}
		rows.Close()

		rows, err = db.QueryContext(ctx, `SELECT lifecycle_id, label FROM list_sector_lifecycle_types`)
		if err != nil {
			internalErr(w, "query list_sector_lifecycle_types failed", err)
			return
		}
		defer rows.Close()
		out.SectorLifecycleTypes = make([]ListSectorLifecycleType, 0)
		for rows.Next() {
			var t ListSectorLifecycleType
			if err := rows.Scan(&t.LifecycleID, &t.Label); err != nil {
				internalErr(w, "scan list_sector_lifecycle_types failed", err)
				return
			}
			out.SectorLifecycleTypes = append(out.SectorLifecycleTypes, t)
		}
		if err := rows.Err(); err != nil {
			internalErr(w, "rows list_sector_lifecycle_types error", err)
			return
		}

		writeJSON(w, out)
	}
}

// sectorBase is the CTE that derives current sector state from the log tables.
// list_piece_digests is always joined so callers can filter on lpd.piece_hex_digest.
// Append WHERE / ORDER BY / LIMIT to complete any query.
// Column order: actor_id, sector_id, piece_hex_digest, lifecycle_id, proving_state,
//
//	deadline_idx, scheduled_expiry_epoch, kib_power, afil_pledge, lifecycle_epoch
const sectorBase = `
WITH latest_lc AS (
    SELECT actor_id, sector_id, MAX(event_epoch) AS epoch
    FROM log_sector_lifecycle
    GROUP BY actor_id, sector_id
),
latest_post AS (
    SELECT actor_id, sector_id, MAX(event_epoch) AS epoch
    FROM log_sector_post
    GROUP BY actor_id, sector_id
)
SELECT
    lsl.actor_id,
    lsl.sector_id,
    lpd.piece_hex_digest,
    lpd.piece_log2_size,
    lsl.lifecycle_id,
    COALESCE(lsp.proving_state, 0) AS proving_state,
    lsl.deadline_idx,
    lsl.scheduled_expiry_epoch,
    lsl.kib_power,
    lsl.afil_pledge,
    lsl.event_epoch                AS lifecycle_epoch
FROM log_sector_lifecycle lsl
JOIN list_piece_digests lpd
    ON  lpd.piece_id  = lsl.piece_id
JOIN latest_lc llc
    ON  llc.actor_id  = lsl.actor_id
    AND llc.sector_id = lsl.sector_id
    AND llc.epoch     = lsl.event_epoch
LEFT JOIN latest_post lp
    ON  lp.actor_id  = lsl.actor_id
    AND lp.sector_id = lsl.sector_id
LEFT JOIN log_sector_post lsp
    ON  lsp.actor_id    = lp.actor_id
    AND lsp.sector_id   = lp.sector_id
    AND lsp.event_epoch = lp.epoch`

func handleRecentSectors(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		limit, offset, err := parsePagination(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		aliveClause := ""
		if !parseIncludeInactive(r) {
			aliveClause = "\nWHERE lsl.lifecycle_id > 0"
		}
		query := sectorBase + aliveClause + `
ORDER BY lifecycle_epoch DESC, lsl.actor_id DESC
LIMIT ? OFFSET ?`
		rows, err := db.QueryContext(r.Context(), query, limit, offset)
		if err != nil {
			internalErr(w, "query failed", err)
			return
		}
		defer rows.Close()
		sectors := scanSectors(w, rows)
		if sectors == nil {
			return
		}
		writeJSON(w, Page[Sector]{Data: sectors, Limit: limit, Offset: offset})
	}
}

func handleSectorsByPieceCID(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		digest, err := parsePieceCIDHexDigest(r.PathValue("piece_cid"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		limit, offset, err := parsePagination(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		aliveClause := ""
		if !parseIncludeInactive(r) {
			aliveClause = "\nAND lsl.lifecycle_id > 0"
		}
		query := sectorBase + `
WHERE lpd.piece_hex_digest = ?` + aliveClause + `
ORDER BY lsl.actor_id, lsl.sector_id
LIMIT ? OFFSET ?`
		rows, err := db.QueryContext(r.Context(), query, digest, limit, offset)
		if err != nil {
			internalErr(w, "query failed", err)
			return
		}
		defer rows.Close()
		sectors := scanSectors(w, rows)
		if sectors == nil {
			return
		}
		writeJSON(w, Page[Sector]{Data: sectors, Limit: limit, Offset: offset})
	}
}

func handleSectorsByProvider(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		providerID, err := pathInt64(r, "provider_id")
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		limit, offset, err := parsePagination(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		aliveClause := ""
		if !parseIncludeInactive(r) {
			aliveClause = "\nAND lsl.lifecycle_id > 0"
		}
		query := sectorBase + `
WHERE lsl.actor_id = ?` + aliveClause + `
ORDER BY lsl.sector_id
LIMIT ? OFFSET ?`
		rows, err := db.QueryContext(r.Context(), query, providerID, limit, offset)
		if err != nil {
			internalErr(w, "query failed", err)
			return
		}
		defer rows.Close()
		sectors := scanSectors(w, rows)
		if sectors == nil {
			return
		}
		writeJSON(w, Page[Sector]{Data: sectors, Limit: limit, Offset: offset})
	}
}

func handleSectorByProviderAndID(db *sql.DB) http.HandlerFunc {
	const query = sectorBase + `
WHERE lsl.actor_id = ? AND lsl.sector_id = ?`

	return func(w http.ResponseWriter, r *http.Request) {
		providerID, err := pathInt64(r, "provider_id")
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		sectorID, err := pathInt64(r, "sector_id")
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s, err := scanSector(db.QueryRowContext(r.Context(), query, providerID, sectorID))
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "sector not found", http.StatusNotFound)
			return
		}
		if err != nil {
			internalErr(w, "query failed", err)
			return
		}
		writeJSON(w, s)
	}
}

func handleSectorByProviderIDAndPiece(db *sql.DB) http.HandlerFunc {
	const query = sectorBase + `
WHERE lpd.piece_hex_digest = ? AND lsl.actor_id = ? AND lsl.sector_id = ?`

	return func(w http.ResponseWriter, r *http.Request) {
		digest, err := parsePieceCIDHexDigest(r.PathValue("piece_cid"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		providerID, err := pathInt64(r, "provider_id")
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		sectorID, err := pathInt64(r, "sector_id")
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s, err := scanSector(db.QueryRowContext(r.Context(), query, digest, providerID, sectorID))
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "sector not found", http.StatusNotFound)
			return
		}
		if err != nil {
			internalErr(w, "query failed", err)
			return
		}
		writeJSON(w, s)
	}
}

// rowScanner is satisfied by both *sql.Row and *sql.Rows.
type rowScanner interface {
	Scan(dest ...any) error
}

func scanSector(row rowScanner) (Sector, error) {
	var s Sector
	var hexDigest string
	var deadlineIdx sql.NullInt16
	var scheduledExpiry sql.NullInt64
	err := row.Scan(
		&s.ActorID, &s.SectorID, &hexDigest, &s.PieceLog2Size,
		&s.LifecycleID, &s.ProvingState,
		&deadlineIdx,
		&scheduledExpiry,
		&s.KibPower, &s.AfilPledge,
		&s.LifecycleEpoch,
	)
	if err != nil {
		return Sector{}, err
	}
	s.PieceCID, err = buildPieceCID(hexDigest)
	if err != nil {
		return Sector{}, fmt.Errorf("build piece CID: %w", err)
	}
	if deadlineIdx.Valid {
		s.DeadlineIdx = &deadlineIdx.Int16
	}
	if scheduledExpiry.Valid {
		s.ScheduledExpiryEpoch = &scheduledExpiry.Int64
	}
	s.IsAlive = s.LifecycleID > 0
	s.IsProving = s.ProvingState > 0
	return s, nil
}

// buildPieceCID reconstructs a Filecoin piece CID from a 64-char uppercase hex digest.
func buildPieceCID(hexDigest string) (string, error) {
	digest, err := hex.DecodeString(hexDigest)
	if err != nil {
		return "", fmt.Errorf("decode hex: %w", err)
	}
	mh, err := multihash.Encode(digest, multihash.SHA2_256_TRUNC254_PADDED)
	if err != nil {
		return "", fmt.Errorf("encode multihash: %w", err)
	}
	return cid.NewCidV1(0xf101, mh).String(), nil
}

func scanSectors(w http.ResponseWriter, rows *sql.Rows) []Sector {
	sectors := make([]Sector, 0)
	for rows.Next() {
		s, err := scanSector(rows)
		if err != nil {
			internalErr(w, "scan failed", err)
			return nil
		}
		sectors = append(sectors, s)
	}
	if err := rows.Err(); err != nil {
		internalErr(w, "rows error", err)
		return nil
	}
	return sectors
}

// parsePieceCIDHexDigest decodes a CID string and returns the digest as a
// 64-character uppercase hex string, matching the piece_hex_digest column format.
func parsePieceCIDHexDigest(cidStr string) (string, error) {
	c, err := cid.Decode(cidStr)
	if err != nil {
		return "", errors.New("invalid piece CID: " + err.Error())
	}
	decoded, err := multihash.Decode(c.Hash())
	if err != nil {
		return "", errors.New("cannot decode multihash: " + err.Error())
	}
	return strings.ToUpper(hex.EncodeToString(decoded.Digest)), nil
}

func parseIncludeInactive(r *http.Request) bool {
	return r.URL.Query().Get("include_inactive") == "true"
}

// parsePagination reads ?limit and ?offset from the request. Limit defaults to 30, max 100.
func parsePagination(r *http.Request) (limit, offset int, err error) {
	limit, offset = 30, 0
	if v := r.URL.Query().Get("limit"); v != "" {
		limit, err = strconv.Atoi(v)
		if err != nil || limit < 1 {
			return 0, 0, errors.New("limit must be a positive integer")
		}
		if limit > 100 {
			limit = 100
		}
	}
	if v := r.URL.Query().Get("offset"); v != "" {
		offset, err = strconv.Atoi(v)
		if err != nil || offset < 0 {
			return 0, 0, errors.New("offset must be a non-negative integer")
		}
	}
	return limit, offset, nil
}

func pathInt64(r *http.Request, key string) (int64, error) {
	v, err := strconv.ParseInt(r.PathValue(key), 10, 64)
	if err != nil {
		return 0, errors.New("invalid " + key + ": must be an integer")
	}
	return v, nil
}

func corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func internalErr(w http.ResponseWriter, msg string, err error) {
	http.Error(w, msg, http.StatusInternalServerError)
	log.Printf("%s: %v", msg, err)
}
