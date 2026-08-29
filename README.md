# eth-mempool-lite

`eth-mempool-lite` is a small, chainless Ethereum execution-layer peer. It uses
public devp2p/RLPx APIs from go-ethereum to discover peers, negotiate the `eth`
capability, request transactions announced through transaction-pool gossip, and
write full transactions as JSON Lines.

It does **not** download headers, blocks, receipts, state, snapshots, or a
consensus-chain database. Its persistent data is limited to a node key and the
small discv4 node-discovery database.

The implementation is pinned to go-ethereum **v1.17.5** and supports the current
Geth protocol set: **eth/72, eth/71, eth/70, and eth/69**.

## What the client does

1. Starts an RLPx devp2p server with outbound peer slots.
2. Bootstraps discv4 from the selected network's built-in Geth bootnodes.
3. Advertises the network's EIP-2124 fork ID in its ENR.
4. Negotiates the highest mutually supported `eth` version.
5. Exchanges `Status` as an honest block-zero, unsynced peer.
6. Receives direct `Transactions` broadcasts.
7. Receives `NewPooledTransactionHashes` announcements, requests unknown hashes
   in batches of at most 256 with `GetPooledTransactions`, and consumes matching
   `PooledTransactions` responses. Responses must match a live request, contain
   only requested hashes, and preserve request order; at most 64 requests may be
   outstanding per peer.
8. Deduplicates transaction hashes and emits one JSON object per transaction.

The ordinary transaction path remains announce → request → response in
`eth/72`. ETH/72 additionally carries a custody bitmap in transaction
announcements and adds blob-cell request/response messages. This client ignores
blob cell data because its purpose is transaction observation, not blob data
availability.

## Build

Go 1.24 or newer is required by go-ethereum v1.17.5.

```bash
git clone https://github.com/Xirynx/eth-mempool-lite.git
cd eth-mempool-lite
go build -trimpath -o eth-mempool-lite .
```

Run the tests with:

```bash
go test ./...
```

## Run

Stream mainnet transactions to a file while logs remain on stderr:

```bash
./eth-mempool-lite \
  --network mainnet \
  --peers 12 \
  --datadir "$HOME/.eth-mempool-lite" \
  > mempool.jsonl
```

Watch a compact live projection with `jq`:

```bash
./eth-mempool-lite --network mainnet --peers 12 \
  | jq -c '{seen_at,hash,from,to,type,value,source,peer_name}'
```

The supported network presets are `mainnet`, `sepolia`, `holesky`, and `hoodi`.
Each preset takes its chain ID, genesis hash, chain configuration, and default
bootnodes from the pinned go-ethereum dependency.

### Static peers

Discovery can be disabled when you already have reachable peers:

```bash
./eth-mempool-lite \
  --network mainnet \
  --no-discovery \
  --static-peer 'enode://PUBLIC_KEY@IP:PORT' \
  > mempool.jsonl
```

`--static-peer` and `--bootnode` are repeatable and accept `enode://` or `enr:`
records.

### Useful flags

| Flag | Default | Purpose |
|---|---:|---|
| `--network` | `mainnet` | Network preset |
| `--peers` | `8` | Maximum simultaneous peers |
| `--dial-ratio` | `1` | Outbound-slot ratio; `1` makes every slot outbound, `2` makes about half outbound |
| `--listen` | `0.0.0.0:0` | TCP/discv4 bind address; port `0` is ephemeral |
| `--datadir` | platform home directory | Node key and discovery database |
| `--seen-cache` | `100000` | Global emitted-hash deduplication capacity |
| `--request-cache` | `20000` | Per-peer announcement-request cache capacity |
| `--include-raw` | `false` | Include canonical raw transaction bytes as `raw_tx` |
| `--stats-interval` | `30s` | Peer/transaction count log interval; `0` disables |
| `--no-discovery` | `false` | Disable discv4; requires a static peer |
| `--no-default-bootnodes` | `false` | Exclude the network preset's bootnodes |

The default `--dial-ratio 1` reserves every peer slot for outbound dials, which
works well behind NAT and does not admit inbound peers. Set `--dial-ratio 2` (or
higher) to reserve inbound capacity. For a publicly reachable listener, choose a
fixed port and permit both TCP and UDP on that port. Outbound TCP and UDP return
traffic must be allowed in every mode.

## Docker

Build:

```bash
docker build -t eth-mempool-lite .
```

Run with persistent identity/discovery data and a fixed TCP/UDP port:

```bash
docker run --rm \
  -p 30304:30304/tcp \
  -p 30304:30304/udp \
  -v eth-mempool-lite-data:/data \
  eth-mempool-lite --network mainnet --peers 12 --dial-ratio 2 \
  > mempool.jsonl
```

On Linux, `--network host` is also convenient for devp2p discovery because it
avoids container port translation.

## JSONL output

Each line is independently valid JSON. Large numeric Ethereum quantities are
encoded as decimal strings to avoid downstream JSON precision loss.

```json
{
  "seen_at": "2026-08-06T12:34:56.789Z",
  "peer_id": "<64-byte-node-id-hex>",
  "peer_name": "Geth/v1.17.5/...",
  "remote": "203.0.113.10:30303",
  "inbound": false,
  "protocol": "eth/72",
  "peer_latest_block": 24000000,
  "source": "pooled_response",
  "hash": "0x...",
  "type": 2,
  "from": "0x...",
  "to": "0x...",
  "nonce": 42,
  "gas": 21000,
  "value": "1000000000000000",
  "chain_id": "1",
  "gas_price": "25000000000",
  "max_fee_per_gas": "30000000000",
  "max_priority_fee_per_gas": "1000000000",
  "input": "0x",
  "input_size": 0,
  "canonical_encoded_size": 111
}
```

`source` is either:

- `broadcast` for a direct `Transactions` message; or
- `pooled_response` for a transaction fetched after a hash announcement.

`input` is the transaction calldata as a `0x`-prefixed hex string, `"0x"` when
there is none; `input_size` is its length in bytes.

`--include-raw` adds a `raw_tx` field holding the canonical RLP encoding as hex.
It is off by default because it roughly doubles line size and, for the common
case, duplicates bytes already available in `input`.

For blob transactions, `raw_tx` is the canonical transaction without a blob
sidecar. Blob versioned hashes and the maximum blob gas fee are emitted, but
blob cells/sidecars are not.

## Resource profile

There is no block or state database and no chain synchronization. Memory use is
principally the p2p stack, decoded in-flight messages, connected peers, and the
two bounded hash caches. Disk use is principally the persistent secp256k1 node
key and discovery records.

Reducing `--peers`, `--seen-cache`, and `--request-cache` lowers resource use at
the cost of network coverage and more duplicate work. The request cache is
per-peer, so this is the first cache to reduce on very small machines.

## Important limitations

This is an **observer**, not a validating Ethereum node:

- The stream is not a canonical or globally complete mempool. Every peer has a
  different view and propagation timing.
- Private order flow, builder relays, direct validator/builder submissions, and
  transactions not gossiped to your peers are invisible.
- Transactions are decoded and sender-recovered, but not checked against
  account nonce, balance, current base fee, chain state, or execution rules.
- A transaction can be stale, replaced, already included, malformed at the
  state level, or later dropped by peers.
- The client does not follow blocks, so it cannot independently mark
  transactions mined or handle reorgs.
- Some peers may deprioritize or disconnect an unsynced observer. More diverse
  peers generally improve coverage.
- Protocol behavior can change. Keep the go-ethereum pin and the supported
  `eth` versions current, and treat all p2p input as untrusted.

For applications that need an authoritative pending set, state-validity checks,
or mined/reorg status, pair this stream with a trusted execution-node RPC or a
hosted data source.

## Protocol references

- Ethereum execution-layer devp2p `eth` capability:
  <https://github.com/ethereum/devp2p/blob/master/caps/eth.md>
- EIP-2124 fork identifier:
  <https://eips.ethereum.org/EIPS/eip-2124>
- Pinned Geth protocol implementation:
  <https://github.com/ethereum/go-ethereum/tree/v1.17.5/eth/protocols/eth>
- Pinned Geth discovery bootnodes:
  <https://github.com/ethereum/go-ethereum/blob/v1.17.5/params/bootnodes.go>

## Licensing

The client source in this repository is MIT licensed. The go-ethereum library is
licensed under LGPL-3.0; see `THIRD_PARTY_NOTICES.md` and the upstream license
terms when distributing binaries.
