package main

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ipfs/go-cid"
	sqlite3 "github.com/mattn/go-sqlite3"
	"github.com/multiformats/go-multihash"
)

//go:embed openapi.yaml
var openAPISpec []byte

//go:embed index.html
var indexHTML []byte

func main() {
	dbDir := "./data/calibnet"
	if v := os.Getenv("DB_DIR"); v != "" {
		dbDir = v
	}

	sql.Register("sqlite3_multi", &sqlite3.SQLiteDriver{
		ConnectHook: func(conn *sqlite3.SQLiteConn) error {
			for _, a := range []struct{ file, schema string }{
				{"pieces.sqlite", "pieces"},
				{"sectors.sqlite", "sectors"},
			} {
				path := filepath.Join(dbDir, a.file)
				if _, err := conn.Exec(
					fmt.Sprintf(`ATTACH DATABASE '%s' AS '%s'`, path, a.schema), nil,
				); err != nil {
					return fmt.Errorf("attach %s: %w", a.file, err)
				}
			}
			return nil
		},
	})

	db, err := sql.Open("sqlite3_multi", filepath.Join(dbDir, "main.sqlite"))
	if err != nil {
		log.Fatalf("open db: %v", err)
	}
	defer db.Close()

	if err := db.Ping(); err != nil {
		log.Fatalf("ping db: %v", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(indexHTML)
	})
	mux.HandleFunc("GET /openapi.yaml", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/yaml")
		w.Write(openAPISpec)
	})
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /meta", handleMeta(db))
	mux.HandleFunc("GET /types", handleTypes(db))
	mux.HandleFunc("GET /providers", handleProviders(db))
	mux.HandleFunc("GET /providers/{provider_id}", handleProviderByID(db))
	mux.HandleFunc("GET /providers/{provider_id}/sectors", handleSectorsByProvider(db))
	mux.HandleFunc("GET /sectors/by-piece/{piece_cid}", handleSectorsByPieceCID(db))
	mux.HandleFunc("GET /providers/{provider_id}/sectors/{sector_id}", handleSectorByProviderAndID(db))

	addr := ":8080"
	if v := os.Getenv("ADDR"); v != "" {
		addr = v
	}
	log.Printf("listening on %s", addr)
	log.Fatal(http.ListenAndServe(addr, corsMiddleware(mux)))
}

func handleMeta(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var curstate string
		err := db.QueryRowContext(r.Context(),
			`SELECT curstate FROM main.meta ORDER BY singleton_row DESC LIMIT 1`,
		).Scan(&curstate)
		if err != nil {
			internalErr(w, "meta query failed", err)
			return
		}
		writeJSON(w, json.RawMessage(curstate))
	}
}

func handleTypes(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		var out Types

		rows, err := db.QueryContext(ctx, `SELECT actor_type_id, label FROM main.list_actor_types`)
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

		rows, err = db.QueryContext(ctx, `SELECT actor_type_id, code_hash, singleton_state FROM main.curstate_actor_types`)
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

		rows, err = db.QueryContext(ctx, `SELECT lifecycle_id, label FROM sectors.list_sector_lifecycle_types`)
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

func handleProviders(db *sql.DB) http.HandlerFunc {
	const query = `
SELECT actor_id, owner_id, beneficiary_id, worker_id,
       sector_log2_size, post_cycle_offset_epochs, consensus_fault_elapsed,
       sectors_per_f04, kib_power_per_f04,
       afil_precommit, afil_pledge, afil_vesting, afil_fee_debt
FROM main.curstate_miners
ORDER BY kib_power_per_f04 DESC, actor_id
LIMIT ? OFFSET ?`

	return func(w http.ResponseWriter, r *http.Request) {
		limit, offset, err := parsePagination(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		rows, err := db.QueryContext(r.Context(), query, limit, offset)
		if err != nil {
			internalErr(w, "query failed", err)
			return
		}
		defer rows.Close()
		miners := make([]CurstateMiner, 0)
		for rows.Next() {
			var m CurstateMiner
			if err := rows.Scan(
				&m.ActorID, &m.OwnerID, &m.BeneficiaryID, &m.WorkerID,
				&m.SectorLog2Size, &m.PostCycleOffsetEpochs, &m.ConsensusFaultElapsed,
				&m.SectorsPerF04, &m.KibPowerPerF04,
				&m.AfilPrecommit, &m.AfilPledge, &m.AfilVesting, &m.AfilFeeDebt,
			); err != nil {
				internalErr(w, "scan failed", err)
				return
			}
			miners = append(miners, m)
		}
		if err := rows.Err(); err != nil {
			internalErr(w, "rows error", err)
			return
		}
		writeJSON(w, Page[CurstateMiner]{Data: miners, Limit: limit, Offset: offset})
	}
}

func handleProviderByID(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		providerID, err := pathInt64(r, "provider_id")
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		miner, err := queryMiner(r.Context(), db, providerID)
		if err != nil {
			internalErr(w, "miner query failed", err)
			return
		}
		if miner == nil {
			http.Error(w, "provider not found", http.StatusNotFound)
			return
		}
		writeJSON(w, miner)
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
		ctx := r.Context()

		includeInactive := parseIncludeInactive(r)

		// Optional sector_id filter
		var sectorIDFilter *int64
		if v := r.URL.Query().Get("sector_id"); v != "" {
			sid, err := strconv.ParseInt(v, 10, 64)
			if err != nil {
				http.Error(w, "sector_id must be an integer", http.StatusBadRequest)
				return
			}
			sectorIDFilter = &sid
		}

		// Paginated sector IDs.
		// When include_inactive=false (default) filter in SQL so LIMIT/OFFSET only
		// counts active sectors — avoids the paginate-then-filter bug.
		var rows *sql.Rows
		if sectorIDFilter != nil {
			rows, err = db.QueryContext(ctx,
				`SELECT DISTINCT sector_id FROM sectors.log_sector_lifecycle
				 WHERE actor_id = ? AND sector_id = ? ORDER BY sector_id LIMIT ? OFFSET ?`,
				providerID, *sectorIDFilter, limit, offset)
		} else if !includeInactive {
			rows, err = db.QueryContext(ctx,
				`SELECT DISTINCT sector_id FROM sectors.log_sector_lifecycle l
				 WHERE actor_id = ? AND lifecycle_id > 0
				   AND event_epoch = (SELECT MAX(event_epoch) FROM sectors.log_sector_lifecycle
				                      WHERE actor_id = ? AND sector_id = l.sector_id)
				 ORDER BY sector_id desc LIMIT ? OFFSET ?`,
				providerID, providerID, limit, offset)
		} else {
			rows, err = db.QueryContext(ctx,
				`SELECT DISTINCT sector_id FROM sectors.log_sector_lifecycle
				 WHERE actor_id = ? ORDER BY sector_id desc LIMIT ? OFFSET ?`,
				providerID, limit, offset)
		}
		if err != nil {
			internalErr(w, "sector list failed", err)
			return
		}
		var sectorIDs []int64
		for rows.Next() {
			var sid int64
			if err := rows.Scan(&sid); err != nil {
				rows.Close()
				internalErr(w, "scan failed", err)
				return
			}
			sectorIDs = append(sectorIDs, sid)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			internalErr(w, "rows error", err)
			return
		}

		// For each sector: latest lifecycle event + piece digest (no log_sector_post)
		sectors := make([]Sector, 0, len(sectorIDs))
		for _, sid := range sectorIDs {
			s := Sector{ActorID: providerID, SectorID: sid}

			var pieceID int64
			var deadlineIdx int16
			var scheduledExpiry int64
			err := db.QueryRowContext(ctx,
				`SELECT piece_id, lifecycle_id, deadline_idx, scheduled_expiry_epoch,
				        kib_power, afil_pledge, event_epoch
				 FROM sectors.log_sector_lifecycle
				 WHERE actor_id = ? AND sector_id = ?
				 ORDER BY event_epoch DESC LIMIT 1`, providerID, sid,
			).Scan(&pieceID, &s.LifecycleID, &deadlineIdx, &scheduledExpiry,
				&s.KibPower, &s.AfilPledge, &s.LifecycleEpoch)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				internalErr(w, "lifecycle fetch failed", err)
				return
			}
			if deadlineIdx >= 0 {
				s.DeadlineIdx = &deadlineIdx
			}
			s.ScheduledExpiryEpoch = &scheduledExpiry

			var hexDigest string
			err = db.QueryRowContext(ctx,
				`SELECT piece_id, piece_hex_digest, piece_log2_size
				 FROM pieces.list_piece_digests WHERE piece_id = ?`, pieceID,
			).Scan(&s.PieceID, &hexDigest, &s.PieceLog2Size)
			if err != nil {
				internalErr(w, "piece fetch failed", err)
				return
			}
			s.PieceCID, err = buildPieceCID(hexDigest)
			if err != nil {
				internalErr(w, "build piece CID failed", err)
				return
			}
			err = db.QueryRowContext(ctx,
				`SELECT proving_state FROM sectors.log_sector_post
				 WHERE actor_id = ? AND sector_id = ?
				 ORDER BY event_epoch DESC LIMIT 1`, providerID, sid,
			).Scan(&s.ProvingState)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				internalErr(w, "post fetch failed", err)
				return
			}
			s.IsAlive = s.LifecycleID > 0
			s.IsProving = s.ProvingState > 0

			if !includeInactive && !s.IsAlive {
				continue
			}
			sectors = append(sectors, s)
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
		ctx := r.Context()

		// 1. Resolve hex digest → piece_id (UNIQUE index on piece_hex_digest)
		var pieceID int64
		err = db.QueryRowContext(ctx,
			`SELECT piece_id FROM pieces.list_piece_digests WHERE piece_hex_digest = ?`, digest,
		).Scan(&pieceID)
		if errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, Page[Sector]{Data: []Sector{}, Limit: limit, Offset: offset})
			return
		}
		if err != nil {
			internalErr(w, "piece lookup failed", err)
			return
		}

		// 2. Get paginated (actor_id, sector_id) pairs for this piece (log_sector_lifecycle_pcid index)
		rows, err := db.QueryContext(ctx,
			`SELECT DISTINCT actor_id, sector_id FROM sectors.log_sector_lifecycle
			 WHERE piece_id = ? ORDER BY actor_id, sector_id LIMIT ? OFFSET ?`,
			pieceID, limit, offset)
		if err != nil {
			internalErr(w, "pairs lookup failed", err)
			return
		}
		type pair struct{ actorID, sectorID int64 }
		var pairs []pair
		for rows.Next() {
			var p pair
			if err := rows.Scan(&p.actorID, &p.sectorID); err != nil {
				rows.Close()
				internalErr(w, "scan failed", err)
				return
			}
			pairs = append(pairs, p)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			internalErr(w, "rows error", err)
			return
		}

		// 3. Fetch each sector via PK lookups
		includeInactive := parseIncludeInactive(r)
		sectors := make([]Sector, 0, len(pairs))
		for _, p := range pairs {
			s, err := fetchSector(ctx, db, p.actorID, p.sectorID)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				internalErr(w, "sector fetch failed", err)
				return
			}
			if !includeInactive && !s.IsAlive {
				continue
			}
			sectors = append(sectors, s)
		}
		writeJSON(w, Page[Sector]{Data: sectors, Limit: limit, Offset: offset})
	}
}

func handleSectorByProviderAndID(db *sql.DB) http.HandlerFunc {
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
		ctx := r.Context()
		s, err := fetchSector(ctx, db, providerID, sectorID)
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "sector not found", http.StatusNotFound)
			return
		}
		if err != nil {
			internalErr(w, "query failed", err)
			return
		}
		miner, err := queryMiner(ctx, db, providerID)
		if err != nil {
			internalErr(w, "miner query failed", err)
			return
		}
		writeJSON(w, ProviderSectorResponse{Provider: miner, Sector: s})
	}
}

func queryMiner(ctx context.Context, db *sql.DB, actorID int64) (*CurstateMiner, error) {
	row := db.QueryRowContext(ctx, `
		SELECT actor_id, owner_id, beneficiary_id, worker_id,
		       sector_log2_size, post_cycle_offset_epochs, consensus_fault_elapsed,
		       sectors_per_f04, kib_power_per_f04,
		       afil_precommit, afil_pledge, afil_vesting, afil_fee_debt
		FROM main.curstate_miners WHERE actor_id = ?`, actorID)
	var m CurstateMiner
	err := row.Scan(
		&m.ActorID, &m.OwnerID, &m.BeneficiaryID, &m.WorkerID,
		&m.SectorLog2Size, &m.PostCycleOffsetEpochs, &m.ConsensusFaultElapsed,
		&m.SectorsPerF04, &m.KibPowerPerF04,
		&m.AfilPrecommit, &m.AfilPledge, &m.AfilVesting, &m.AfilFeeDebt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}

func fetchSector(ctx context.Context, db *sql.DB, actorID, sectorID int64) (Sector, error) {
	s := Sector{ActorID: actorID, SectorID: sectorID}

	// Latest lifecycle event — PK prefix (actor_id, sector_id) + backward scan
	var pieceID int64
	var deadlineIdx int16
	var scheduledExpiry int64
	err := db.QueryRowContext(ctx,
		`SELECT piece_id, lifecycle_id, deadline_idx, scheduled_expiry_epoch,
		        kib_power, afil_pledge, event_epoch
		 FROM sectors.log_sector_lifecycle
		 WHERE actor_id = ? AND sector_id = ?
		 ORDER BY event_epoch DESC LIMIT 1`, actorID, sectorID,
	).Scan(&pieceID, &s.LifecycleID, &deadlineIdx, &scheduledExpiry,
		&s.KibPower, &s.AfilPledge, &s.LifecycleEpoch)
	if err != nil {
		return Sector{}, err
	}
	// deadline_idx = -1 means unassigned in the new schema
	if deadlineIdx >= 0 {
		s.DeadlineIdx = &deadlineIdx
	}
	s.ScheduledExpiryEpoch = &scheduledExpiry

	// Latest post event — PK prefix; proving_state defaults to 0 if no rows
	err = db.QueryRowContext(ctx,
		`SELECT proving_state FROM sectors.log_sector_post
		 WHERE actor_id = ? AND sector_id = ?
		 ORDER BY event_epoch DESC LIMIT 1`, actorID, sectorID,
	).Scan(&s.ProvingState)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Sector{}, err
	}

	// Piece digest — PK lookup
	var hexDigest string
	err = db.QueryRowContext(ctx,
		`SELECT piece_id, piece_hex_digest, piece_log2_size
		 FROM pieces.list_piece_digests WHERE piece_id = ?`, pieceID,
	).Scan(&s.PieceID, &hexDigest, &s.PieceLog2Size)
	if err != nil {
		return Sector{}, err
	}

	s.PieceCID, err = buildPieceCID(hexDigest)
	if err != nil {
		return Sector{}, fmt.Errorf("build piece CID: %w", err)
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
