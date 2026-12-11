# filecoin-tools-indexer-api

## Overview

Read-only REST API for querying Filecoin storage indexer data — sectors, pieces, and storage providers. All responses are JSON.

| Property | Value |
| --- | --- |
| Base URL | `http://localhost:8080` |
| Configurable via | `ADDR` env var, `DB_PATH` env var for the database |
| Content-Type | `application/json` |
| Auth | None |

### Errors

Errors return plain text with an appropriate HTTP status code.

| Status | Meaning |
| --- | --- |
| `400 Bad Request` | Invalid path parameter (bad CID format, non-integer ID) |
| `404 Not Found` | No matching record |
| `500 Internal Server Error` | Database or server fault |

## Models

All monetary fields (`afil_*`) are attoFIL as decimal strings. All byte sizes (`bytes_*`) are decimal strings. The database schema is split into three families.

### Sector *(API response type)*

Returned by all endpoints. Derived from the most recent rows in `log_sector_lifecycle` and `log_sector_post` for a given `(actor_id, sector_id)` pair.

| Field | Type | Description |
| --- | --- | --- |
| `actor_id` | `integer` | Storage provider actor ID |
| `sector_id` | `integer` | Sector number within the provider |
| `piece_id` | `integer` | Stable ID of the piece in `list_piece_digests` |
| `piece_cid` | `string` | Filecoin piece CID (e.g. `baga6ea4sea...`) |
| `lifecycle_id` | `integer` | Lifecycle state code (see `ListSectorLifecycleType`) |
| `piece_log2_size` | `integer` | log₂ of the piece size in bytes (e.g. 35 = 32 GiB sector) |
| `is_alive` | `boolean` | `true` when `lifecycle_id > 0` |
| `proving_state` | `integer` | Latest PoSt proving state: `1` = proved, `0` = not proved, `-1` = skipped/failed |
| `is_proving` | `boolean` | `true` when `proving_state > 0` |
| `deadline_idx` | `integer\|null` | Assigned PoSt deadline window (0–47); `null` if unassigned |
| `scheduled_expiry_epoch` | `integer\|null` | Chain epoch at which the sector expires; `null` if not yet set |
| `kib_power` | `integer` | Raw byte power in KiB |
| `afil_pledge` | `string` | Pledge collateral in attoFIL |
| `lifecycle_epoch` | `integer` | Chain epoch of the most recent lifecycle event |

### Provider response types

**ProviderSectorResponse** — returned by single-sector provider endpoints

| Field | Type | Description |
| --- | --- | --- |
| `provider` | `CurstateMiner \| null` | Current miner state; `null` if provider is not in curstate |
| `sector` | `Sector` | The requested sector |

### List tables *(stable, append-only IDs)*

**ListActorType**

| Field | Type | Description |
| --- | --- | --- |
| `actor_type_id` | `integer` | Stable type ID |
| `label` | `string` | Human-readable label (e.g. `storageminer`, `account`) |

**CurstateActor**

| Field | Type | Description |
| --- | --- | --- |
| `actor_id` | `integer` | Actor ID |
| `actor_type_id` | `integer` | References `ListActorType` |
| `next_nonce` | `integer` | Next message nonce |
| `afil_balance` | `string` | Current balance in attoFIL |

**ListPieceDigest**

| Field | Type | Description |
| --- | --- | --- |
| `piece_id` | `integer` | Piece ID |
| `hex_digest` | `string` | 64-character uppercase hex digest |
| `piece_log2_size` | `integer` | log₂ of piece size in bytes (0–36, e.g. `35` = 32 GiB) |

**ListSectorLifecycleType**

| Field | Type | Description |
| --- | --- | --- |
| `lifecycle_id` | `integer` | Lifecycle state code; `> 0` means the sector is alive |
| `label` | `string` | Human-readable label |

### Log tables *(append-only; latest epoch = current state)*

**LogSectorLifecycle** — one row per lifecycle event per sector

| Field | Type | Description |
| --- | --- | --- |
| `sector_id` | `integer` | Sector number |
| `actor_id` | `integer` | Storage provider actor ID |
| `event_epoch` | `integer` | Chain epoch of this event |
| `piece_id` | `integer` | References `ListPieceDigest` |
| `scheduled_expiry_epoch` | `integer\|null` | Epoch at which the sector expires |
| `lifecycle_id` | `integer` | Lifecycle state at this epoch |
| `deadline_idx` | `integer\|null` | Assigned PoSt deadline window (0–47) |
| `kib_power` | `integer` | Byte power in KiB at this epoch |
| `afil_pledge` | `string` | Pledge at this epoch |

**LogSectorPost** — one row per PoSt event per sector

| Field | Type | Description |
| --- | --- | --- |
| `sector_id` | `integer` | Sector number |
| `actor_id` | `integer` | Storage provider actor ID |
| `event_epoch` | `integer` | Chain epoch of this PoSt event |
| `proving_state` | `integer` | `1` = proved, `0` = not proved, `-1` = skipped/failed |

### Curstate tables *(fully rewritten each epoch)*

**CurstateActorType**

| Field | Type | Description |
| --- | --- | --- |
| `actor_type_id` | `integer` | References `ListActorType` |
| `code_hash` | `string` | Base32 hash of the actor's current Wasm bytecode |
| `singleton_state` | `object\|null` | Chain-level singleton state, if any |

**CurstateMiner**

| Field | Type | Description |
| --- | --- | --- |
| `actor_id` | `integer` | Actor ID |
| `owner_id` | `integer` | Owner actor ID |
| `beneficiary_id` | `integer` | Beneficiary actor ID |
| `worker_id` | `integer` | Worker actor ID |
| `post_cycle_offset_epochs` | `integer` | WPoSt proving offset in epochs |
| `sectors_per_f04` | `integer` | Sector count reported via f04 |
| `kib_power_per_f04` | `integer` | Power in KiB reported via f04 |
| `afil_precommit` | `string` | Locked precommit funds in attoFIL |
| `afil_pledge` | `string` | Total locked pledge in attoFIL |
| `afil_vesting` | `string` | Vesting funds in attoFIL |
| `afil_fee_debt` | `string` | Accumulated fee debt in attoFIL |

**CurstateMeta** — singleton, no relationships

| Field | Type | Description |
| --- | --- | --- |
| `schema_version` | `object` | Current schema version descriptor |
| `state` | `object` | Arbitrary chain-level state snapshot |

All monetary fields (`afil_*`) are attoFIL as decimal strings. All byte sizes (`bytes_*`) are decimal strings.

### Sector

Returned by all four endpoints.

| Field | Type | Description |
| --- | --- | --- |
| `actor_id` | `integer` | Storage provider actor ID |
| `sector_id` | `integer` | Sector number within the provider |
| `piece_id` | `integer` | Internal piece reference ID |
| `state` | `integer` | `0` = precommit, `1` = active, `2` = faulty |
| `bytes_power` | `string` | Raw byte power contributed by this sector |
| `afil_pledge` | `string` | Initial pledge collateral in attoFIL |

### PieceDigest

Not returned directly by the current endpoints; used internally to resolve piece CIDs.

| Field | Type | Description |
| --- | --- | --- |
| `piece_id` | `integer` | Internal piece ID |
| `digest` | `string` | Base64-encoded raw 32-byte SHA2-256-trunc254-padded digest |
| `piece_log2_size` | `integer` | log₂ of the piece size in bytes (e.g. `35` = 32 GiB) |

### ActorType

| Field | Type | Description |
| --- | --- | --- |
| `actor_type_id` | `integer` | Internal type ID |
| `code_cid` | `string` | CID of the actor's Wasm bytecode |
| `label` | `string` | Human-readable label (e.g. `storageminer`, `account`) |
| `singleton_state` | `object\|null` | Chain-level singleton state, if any |

### Actor

| Field | Type | Description |
| --- | --- | --- |
| `actor_id` | `integer` | Actor ID |
| `actor_type_id` | `integer` | References `ActorType.actor_type_id` |
| `next_nonce` | `integer` | Next message nonce |
| `afil_balance` | `string` | Current balance in attoFIL |

### SP (Storage Provider)

| Field | Type | Description |
| --- | --- | --- |
| `actor_id` | `integer` | Actor ID (same as the miner actor) |
| `owner` | `integer` | Owner actor ID |
| `beneficiary` | `integer` | Beneficiary actor ID |
| `worker` | `integer` | Worker actor ID |
| `afil_pledge` | `string` | Total locked pledge in attoFIL |
| `afil_vesting` | `string` | Vesting funds in attoFIL |
| `bytes_rbp` | `string` | Raw byte power |
| `bytes_qap` | `string` | Quality-adjusted power |
| `sector_log2_size` | `integer` | log₂ of sector size (e.g. `35` = 32 GiB) |

### SectorEvent

| Field | Type | Description |
| --- | --- | --- |
| `event_id` | `integer` | Event ID |
| `actor_id` | `integer` | Storage provider actor ID |
| `sector_id` | `integer` | Sector number |

## Endpoints

### GET /meta

Returns schema version and current chain state from the `curstate_meta` singleton table.

**Response** — `200 OK`, `CurstateMeta`.

| Field | Type | Description |
| --- | --- | --- |
| `schema_version` | JSON | Schema version descriptor. |
| `state` | JSON | Full current chain state object. |

---

### Pagination

List endpoints (`/sectors/by-piece/{piece_cid}`, `/providers`) accept the following query parameters:

| Param | Type | Default | Description |
| --- | --- | --- | --- |
| `limit` | `integer` | `30` | Number of results to return. Capped at `100`. |
| `offset` | `integer` | `0` | Number of results to skip. |

List responses are wrapped in a pagination object:

```json
{
  "data": [ /* array of Sector */ ],
  "limit": 30,
  "offset": 0
}
```

To check for more results, compare `len(data)` to `limit` — if equal, there may be another page at `offset + limit`.

---

### GET /sectors/by-piece/{piece\_cid}

Returns all sectors across all providers that contain the given piece.

**Path parameters**

| Param | Type | Description |
| --- | --- | --- |
| `piece_cid` | `string` | CIDv1 piece CID (e.g. `baga6ea4sea...`) |

**Query parameters**

| Parameter | Type | Description |
| --- | --- | --- |
| `include_inactive` | boolean | Include sectors where `lifecycle_id = 0`. Default: `false` |
| `limit` | integer | See [Pagination](#pagination) |
| `offset` | integer | See [Pagination](#pagination) |

**Response** — `200 OK`, array of [Sector](#sector-api-response-type) (empty array if none found)

&#91; { "actor\_id": 1, "sector\_id": 1, "piece\_cid": "baga6ea4seaqkdmwd2ts7nj5yzhiod4vdwtc5nz7yvgymduxd6ss3nr6y5hykdmq", "lifecycle\_id": 1, "is\_alive": true, "proving\_state": 1, "is\_proving": true, "deadline\_idx": 5, "scheduled\_expiry\_epoch": 3500000, "kib\_power": 33554432, "afil\_pledge": "10000000000000000000", "lifecycle\_epoch": 4192000 } \]

---

### GET /providers/{provider\_id}/sectors/{sector\_id}

Returns a single sector by provider and sector number.

**Path parameters**

| Param | Type | Description |
| --- | --- | --- |
| `provider_id` | `integer` | Storage provider actor ID |
| `sector_id` | `integer` | Sector number within the provider |

**Response** — `200 OK`, `ProviderSectorResponse` with `provider` (`CurstateMiner | null`) and `sector` (`Sector`); `404` if not found.

```json
{
  "provider": {
    "actor_id": 1000, "owner_id": 999, "beneficiary_id": 999, "worker_id": 998,
    "post_cycle_offset_epochs": 2, "sectors_per_f04": 512, "kib_power_per_f04": 32,
    "afil_precommit": "0", "afil_pledge": "1000000000000000000",
    "afil_vesting": "500000000000000000", "afil_fee_debt": "0"
  },
  "sector": {
    "actor_id": 1000, "sector_id": 1, "piece_id": 42,
    "piece_cid": "baga6ea4seaq...", "piece_log2_size": 35,
    "lifecycle_id": 1, "is_alive": true, "proving_state": 1, "is_proving": true,
    "deadline_idx": 3, "scheduled_expiry_epoch": 4200000,
    "kib_power": 33554432, "afil_pledge": "1000000000000000000", "lifecycle_epoch": 3900000
  }
}
```

---

### GET /providers/{provider\_id}

Returns the `curstate_miners` record for a single storage provider.

**Path parameters**

| Parameter | Type | Description |
| --- | --- | --- |
| `provider_id` | integer | The actor ID of the provider. |

**Response** — `200 OK`, `CurstateMiner`. `404` if no provider with that ID exists.

```json
{
  "actor_id": 1000,
  "owner_id": 999,
  "beneficiary_id": 999,
  "worker_id": 998,
  "post_cycle_offset_epochs": 2,
  "sectors_per_f04": 512,
  "kib_power_per_f04": 32768,
  "afil_precommit": "0",
  "afil_pledge": "1000000000000000000",
  "afil_vesting": "500000000000000000",
  "afil_fee_debt": "0"
}
```

---

### GET /providers/{provider\_id}/sectors

Returns a paginated list of sectors for a given storage provider. Joins with `list_piece_digests` only — no PoSt data.

**Path parameters**

| Param | Type | Description |
| --- | --- | --- |
| `provider_id` | `integer` | Storage provider actor ID |

**Query parameters**

| Param | Type | Default | Description |
| --- | --- | --- | --- |
| `limit` | `integer` | `30` | Page size, max `100` |
| `offset` | `integer` | `0` | Zero-based offset |
| `sector_id` | `integer` | — | Filter to a specific sector number |
| `include_inactive` | `boolean` | `false` | Include sectors where `lifecycle_id = 0` |

**Response** — `200 OK`, `Page[Sector]`. `proving_state` and `is_proving` are always `0`/`false` for this endpoint.

---

### GET /providers

Returns a paginated list of storage providers from `curstate_miners`, ordered by `actor_id`.

**Query parameters**

| Parameter | Type | Required | Description |
| --- | --- | --- | --- |
| `limit` | integer | no | Page size. Default 30, max 100. |
| `offset` | integer | no | Zero-based offset. Default 0. |

**Response** — `200 OK`, `Page[CurstateMiner]`.

```json
{
  "data": [
    {
      "actor_id": 1000,
      "owner_id": 999,
      "beneficiary_id": 999,
      "worker_id": 998,
      "post_cycle_offset_epochs": 2,
      "sectors_per_f04": 512,
      "kib_power_per_f04": 32768,
      "afil_precommit": "0",
      "afil_pledge": "1000000000000000000",
      "afil_vesting": "500000000000000000",
      "afil_fee_debt": "0"
    }
  ],
  "limit": 30,
  "offset": 0
}
```

---

### GET /types

Returns all lookup tables in a single payload: actor types (stable list and current code hashes) and sector lifecycle types.

No parameters.

**Response** — `200 OK`, single `Types` object.

| Field | Type | Description |
| --- | --- | --- |
| `actor_types` | `ListActorType[]` | Stable list of actor type IDs and labels |
| `curstate_actor_types` | `CurstateActorType[]` | Current code hashes per actor type; `singleton_state` is present only for actors with a singleton state blob |
| `sector_lifecycle_types` | `ListSectorLifecycleType[]` | Stable list of lifecycle IDs and labels |

```json
{
  "actor_types": [
    { "actor_type_id": 1, "label": "storageminer" },
    { "actor_type_id": 2, "label": "multisig" }
  ],
  "curstate_actor_types": [
    { "actor_type_id": 1, "code_hash": "bafy…", "singleton_state": null },
    { "actor_type_id": 4, "code_hash": "bafy…", "singleton_state": { "version": 12 } }
  ],
  "sector_lifecycle_types": [
    { "lifecycle_id": 0, "label": "precommit" },
    { "lifecycle_id": 1, "label": "active" },
    { "lifecycle_id": 2, "label": "faulty" }
  ]
}
```
