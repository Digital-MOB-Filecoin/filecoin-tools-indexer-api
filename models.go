package main

import "encoding/json"

// List tables: stable, append-only IDs — nothing ever changes.

type ListActorType struct {
	ActorTypeID int32  `json:"actor_type_id"`
	Label       string `json:"label"`
}

type ListPieceDigest struct {
	PieceID       int64  `json:"piece_id"`
	HexDigest     string `json:"hex_digest"`      // 64-char uppercase hex
	PieceLog2Size int16  `json:"piece_log2_size"` // 0–36
}

type ListSectorLifecycleType struct {
	LifecycleID int16  `json:"lifecycle_id"`
	Label       string `json:"label"`
}

// Log tables: append-only history; current state = row with MAX(event_epoch) per (actor_id, sector_id).

type LogSectorLifecycle struct {
	SectorID              int64   `json:"sector_id"`
	ActorID               int32   `json:"actor_id"`
	EventEpoch            int32   `json:"event_epoch"`
	PieceID               int64   `json:"piece_id"`
	ScheduledExpiryEpoch  *int32  `json:"scheduled_expiry_epoch"` // nullable
	LifecycleID           int16   `json:"lifecycle_id"`
	DeadlineIdx           *int16  `json:"deadline_idx"` // 0–47; null if unassigned
	KibPower              int64   `json:"kib_power"`
	AfilPledge            string  `json:"afil_pledge"`
}

type LogSectorPost struct {
	SectorID     int64 `json:"sector_id"`
	ActorID      int32 `json:"actor_id"`
	EventEpoch   int32 `json:"event_epoch"`
	ProvingState int16 `json:"proving_state"` // -1 = skipped/failed, 0 = not proved, 1 = proved
}

// Curstate tables: fully rewritten every epoch, no stable references.

type CurstateActorType struct {
	ActorTypeID    int32            `json:"actor_type_id"`
	CodeHash       string           `json:"code_hash"`
	SingletonState *json.RawMessage `json:"singleton_state,omitempty"`
}

// CurstateActor replaces the former list_actors — now a curstate table with balance/nonce.
type CurstateActor struct {
	ActorID     int32  `json:"actor_id"`
	ActorTypeID int32  `json:"actor_type_id"`
	NextNonce   int32  `json:"next_nonce"`
	AfilBalance string `json:"afil_balance"`
}

type CurstateMiner struct {
	ActorID               int32  `json:"actor_id"`
	OwnerID               int32  `json:"owner_id"`
	BeneficiaryID         int32  `json:"beneficiary_id"`
	WorkerID              int32  `json:"worker_id"`
	SectorLog2Size        int16  `json:"sector_log2_size"`
	PostCycleOffsetEpochs int16  `json:"post_cycle_offset_epochs"`
	ConsensusFaultElapsed int32  `json:"consensus_fault_elapsed"`
	SectorsPerF04         int32  `json:"sectors_per_f04"`
	KibPowerPerF04        int64  `json:"kib_power_per_f04"`
	AfilPrecommit         string `json:"afil_precommit"`
	AfilPledge            string `json:"afil_pledge"`
	AfilVesting           string `json:"afil_vesting"`
	AfilFeeDebt           string `json:"afil_fee_debt"`
}

// CurstateMeta is a singleton — one row, no relationships.
type CurstateMeta struct {
	SchemaVersion json.RawMessage `json:"schema_version"`
	State         json.RawMessage `json:"state"`
}

// Types is the response for GET /types — all lookup/type tables in one payload.
type Types struct {
	ActorTypes           []ListActorType           `json:"actor_types"`
	CurstateActorTypes   []CurstateActorType       `json:"curstate_actor_types"`
	SectorLifecycleTypes []ListSectorLifecycleType `json:"sector_lifecycle_types"`
}

type ProviderSectorResponse struct {
	Provider *CurstateMiner `json:"provider"`
	Sector   Sector         `json:"sector"`
}

// Page is the paginated response wrapper for list endpoints.
type Page[T any] struct {
	Data   []T `json:"data"`
	Limit  int `json:"limit"`
	Offset int `json:"offset"`
}

// Sector is the unified API response type for a sector's current state.
// Derived from the most recent rows in log_sector_lifecycle and log_sector_post.
// IsAlive = LifecycleID > 0; IsProving = ProvingState > 0 (1=proved, -1=skipped/failed, 0=not proved).
type Sector struct {
	ActorID              int64  `json:"actor_id"`
	SectorID             int64  `json:"sector_id"`
	PieceID              int64  `json:"piece_id"`
	PieceCID             string `json:"piece_cid"`
	PieceLog2Size        int16  `json:"piece_log2_size"`
	LifecycleID          int16  `json:"lifecycle_id"`
	IsAlive              bool   `json:"is_alive"`
	ProvingState         int16  `json:"proving_state"`
	IsProving            bool   `json:"is_proving"`
	DeadlineIdx          *int16 `json:"deadline_idx"`
	ScheduledExpiryEpoch *int64 `json:"scheduled_expiry_epoch"`
	KibPower             int64  `json:"kib_power"`
	AfilPledge           string `json:"afil_pledge"`
	LifecycleEpoch       int64  `json:"lifecycle_epoch"`
}
