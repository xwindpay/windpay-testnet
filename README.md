# Windpay Node (testnet)

The Go client for the **Windpay** blockchain. A fork of
[bnb-chain/bsc](https://github.com/bnb-chain/bsc), which is itself a fork of
[go-ethereum](https://github.com/ethereum/go-ethereum).

Windpay runs Parlia — stake-based proof of authority with BLS fast finality.

> **This is the testnet build.** `BreatheBlockInterval` is shortened to 10
> minutes so validator-set updates can be observed quickly. The mainnet client
> is a separate repository (`windpay-mainnet`) with the production 1-day
> interval and the block-817,034 Clique fork. The two are not interchangeable:
> a node built from this repository will not follow mainnet.

## Networks

| | Testnet |
|---|---|
| Chain ID | 5552040 |
| Block time | 3 seconds |
| Validators | 4 |
| Minimum gas price | 476,190,476,191 wei |
| Fee split | 50 % burned to `0x…dEaD`, 50 % to the sealing validator, fixed in code |
| RPC | https://rpc.windpay.org/trpc |
| WebSocket | wss://rpc.windpay.org/trpcws |
| Explorer | https://texplorer.windpay.org |

The system-contract bytecode this client installs at its fork blocks is embedded
in `core/systemcontracts/`.

## Consensus rules and fork schedule

Windpay adds consensus rules to upstream Parlia. Each one starts at a block
recorded in `config/genesis.json`, so a node syncing from genesis replays every
era under the rules it was produced with.

| Block | Genesis key | Rule |
|---|---|---|
| 271,500 | `windpayRenameBlock` | system contracts replaced with Windpay-named builds |
| 745,600 | `windpayBurnLockBlock` | fee split fixed in code: 50 % burned, 50 % to the validator |
| 1,784,050 | `windpayWNSGuardBlock` | a sender needs an active Windpay name |
| 1,878,500 | `windpayBlocklistBlock` | account freezing becomes a consensus rule |
| 1,986,500 | `windpayPQBlock`, `windpayPQLockBlock` | ML-DSA type-5 transactions and the Key Registry |

**Use the `config/genesis.json` in this repository, unmodified.** A genesis
without these keys produces a node that accepts blocks the network rejects
from the first fork block on.

### Required environment variables

Three rules read contract addresses from the environment, not from genesis.
Every node must set exactly these values:

| Variable | Value |
|---|---|
| `WINDPAY_WNS_GUARD_CONTRACT` | `0x3CF52445e511326549618642eDd58B94B3EC8A67` |
| `WINDPAY_WNS_EMERGENCY` | `0x5EFCB37d6bEF5198395ED04bA7FF7f9b17Cf4716` |
| `WINDPAY_PERMISSIONING_CONTRACT` | `0x3fC6ad12f9dE37135C8aD22859741C2F9A380A46` |

- `WINDPAY_WNS_GUARD_CONTRACT` and `WINDPAY_WNS_EMERGENCY` drive the name
  requirement for senders.
- `WINDPAY_PERMISSIONING_CONTRACT` is the freeze list.

Every rule fails **open**. A node without the variables, or with no state for a
contract, allows the transaction. A node that only follows the chain therefore
still accepts every valid block. However, it also admits transactions into its
pool that every other node refuses. A **validator** without them produces blocks
the network rejects. Set them on every node.


## Build

    go run build/ci.go install -static ./cmd/geth
    go run build/ci.go install -static ./cmd/bootnode

Requires Go 1.25 — the go.mod of this fork needs it. A static build also needs
`g++`, not only `gcc`: Parlia links herumi/bls-eth-go-binary for fast-finality
BLS signatures, and static linking needs libstdc++.a, which only the g++ package
carries. Without it the link fails with "cannot find -lstdc++" several minutes
into the compile.

Container build, from this directory:

    docker build -t windpay/node:latest .

`make docker` does the same. The image builds geth in a `golang:1.26-alpine`
stage, then copies the binary into Alpine with `docker-entrypoint.sh` as its
entrypoint, running as an unprivileged `windpay` user with the chain data on a
volume at `/data` and 8545/8546/8547/30303 exposed.

`Dockerfile.windpay` is a second recipe. It builds the same `geth` into the
image layout Windpay's own nodes use: it runs as root, its entrypoint is `geth`
itself (no entrypoint script), and every setting is passed as a flag.

## Running a node

> **Read this first.** Windpay runs no public bootstrap nodes. A node built from
> this repository will start, report **0 peers** and never sync until you add a
> peer address you have been given. That is the network's configuration, not a
> fault in the build. See [Peering](#peering) below.

Everything a node needs besides the binary lives in `config/`:

| File | Purpose |
|---|---|
| `config/genesis.json` | Testnet genesis, chain ID **5552040**, with every fork in the schedule above. Defines the chain; a node initialised from a different genesis will reject every block this network produces. |
| `config/config.toml` | Node settings. `docker-entrypoint.sh` also reads `DataDir` out of it. |

### With Docker

```bash
docker build -t windpay/node:latest .

docker run -d --name windpay-node \
  -v $(pwd)/config:/windpay/config:ro \
  -v windpay-data:/data \
  -p 127.0.0.1:8545:8545 \
  -p 30303:30303 -p 30303:30303/udp \
  -e WINDPAY_WNS_GUARD_CONTRACT=0x3CF52445e511326549618642eDd58B94B3EC8A67 \
  -e WINDPAY_WNS_EMERGENCY=0x5EFCB37d6bEF5198395ED04bA7FF7f9b17Cf4716 \
  -e WINDPAY_PERMISSIONING_CONTRACT=0x3fC6ad12f9dE37135C8aD22859741C2F9A380A46 \
  windpay/node:latest \
    --networkid=5552040 \
    --syncmode=full \
    --http --http.addr=0.0.0.0 --http.port=8545 \
    --http.api=eth,net,web3,parlia,txpool \
    --http.vhosts='*'
```

The `config` mount is **required**. The image does not bake `config/` in, because
genesis and peer list differ per deployment; `docker-entrypoint.sh` looks for
`/windpay/config/genesis.json` and runs `geth init` with it the first time the
data volume is empty. Without the mount the container exits immediately.

Bind the RPC port to `127.0.0.1` as shown. An HTTP RPC port on `0.0.0.0` is an
open, unauthenticated endpoint; put a reverse proxy with TLS in front if it must
be reachable.

### Without Docker

```bash
go run build/ci.go install -static ./cmd/geth

./build/bin/geth --datadir ./windpay-data init ./config/genesis.json

export WINDPAY_WNS_GUARD_CONTRACT=0x3CF52445e511326549618642eDd58B94B3EC8A67
export WINDPAY_WNS_EMERGENCY=0x5EFCB37d6bEF5198395ED04bA7FF7f9b17Cf4716
export WINDPAY_PERMISSIONING_CONTRACT=0x3fC6ad12f9dE37135C8aD22859741C2F9A380A46

./build/bin/geth \
  --datadir ./windpay-data \
  --config ./config/config.toml \
  --networkid 5552040 \
  --syncmode full \
  --http --http.port 8545 --http.api eth,net,web3,parlia,txpool
```

Tested on 2026-12-16: an image built from this repository with
`docker build`, started from an empty data volume with the Docker command above
(`--syncmode=full`) and one testnet peer, re-ran every block from 0 to the head
of the testnet (about 2,080,000 blocks) in under 2 hours. Its block hashes
matched the production nodes, including the ML-DSA fork block 1,986,500.

`geth init` is only needed once. Re-running it on an initialised data directory
is harmless but does nothing.

### Peering

Discovery is disabled (`NoDiscovery = true` in `config/config.toml`) because
there is nothing to discover: Windpay publishes no bootnodes and no DNS
discovery tree, and `params/bootnodes.go` is intentionally empty.

To join the network, obtain an enode address from the network operator and add
it to `config/config.toml`:

```toml
[Node.P2P]
StaticNodes = [
  "enode://<128-hex node id>@<host>:30303",
]
TrustedNodes = [
  "enode://<128-hex node id>@<host>:30303",
]
```

Windpay's P2P port is **30303**. Upstream BNB Smart Chain uses 30311, so an
enode copied from BSC documentation will not reach this network.

To get your own node's enode, for giving to a peer:

```bash
geth attach --exec "admin.nodeInfo.enode" /path/to/geth.ipc
```

### Checking it works

```bash
# Are we following the chain?
geth attach --exec "eth.blockNumber" /path/to/geth.ipc

# How many peers? Zero means the StaticNodes list is empty or unreachable.
geth attach --exec "admin.peers.length" /path/to/geth.ipc

# Compare against the public endpoint
curl -s -X POST https://rpc.windpay.org/trpc \
  -H 'Content-Type: application/json' \
  -d '{"jsonrpc":"2.0","method":"eth_blockNumber","params":[],"id":1}'
```

A healthy node sits within a block or two of the public endpoint and advances
every 3 seconds.

### If it will not sync

| Symptom | Cause |
|---|---|
| `BAD BLOCK` in the log, or the node stops at a fork block | It was initialised from an older `genesis.json` without the current forks. Delete the data directory and re-init from this repository's `config/genesis.json`. |
| `admin.peers.length` is 0 | `StaticNodes` empty or unreachable. This is the default state of a fresh clone. |
| Peers connect then drop | Genesis mismatch — the node was initialised from a different `genesis.json`. Delete the data directory and re-init. |
| `Failed to unlock account` | Validator-only; the keystore password file does not match the key. |
| Container exits immediately | The `config/` mount is missing, so `genesis.json` was not found. |

### Running a validator

Producing blocks additionally requires a registered validator with self-stake,
a consensus key and a BLS vote key. `cmd/blsproof` in this repository generates
the BLS proof-of-possession that registration requires.

Never run the same consensus key on two machines. Both will sign at the same
height, which is double-signing, and it is slashed.

## Changes from upstream

See [WINDPAY-CHANGES.md](WINDPAY-CHANGES.md), which is also the modification
notice GPL-3.0 requires. In summary:

- `BreatheBlockInterval` shortened from 1 day to 10 minutes, so validator-set
  updates can be observed on a testnet. **A mainnet build must restore 1 day.**
- `cmd/blsproof`, a helper that produces a validator's BLS proof-of-possession.
- The system contracts are replaced with Windpay-named builds at a fork block -
  see `core/systemcontracts/windpay_rename.go`.
- **Fee burn lock**: 50 % of every fee burned, fixed in the ValidatorSet code (`core/systemcontracts/windpay_burnlock.go`).
- **Name requirement for senders** (`core/wnsguard`).
- **Account freezing as a consensus rule**, sender only (`core/permissioning`).
- **ML-DSA post-quantum transactions** (type 5, `core/types/tx_pq.go`), the Key Registry system contract at `0x…5000` (`core/pqkeys`), and `cmd/pqtx`, a command-line tool that sends them.
- BNB Chain's historical hardfork upgrades were removed. Every one was keyed to
  BNB's own three networks, so on Windpay they could never apply.
- BSC and BNB names were renamed to Windpay and WIND throughout.

## Names that are deliberately still BSC or BNB

Four categories, none of which can change:

    eth/protocols/windpay/protocol.go
        const ProtocolName = "bsc"
        The string peers exchange to agree they speak the same protocol. A node
        built with a different value cannot peer with the running validators,
        which would halt the chain.

    consensus/parlia/abi.go
        The embedded ABI JSON of the system contracts. Parlia packs
        fourteen methods through it:

            addNodeIDs            getValidatorElectionInfo
            deposit               getValidators
            distributeFinalityReward   init
            getMiningValidators   initialize
            getNodeIDs            maxElectedValidators
            getTurnLength         removeNodeIDs
                                  slash
                                  updateValidatorSetV2

        Those fourteen must match the deployed contracts exactly or the call
        reverts. Everything else in the file is declarations parlia never
        packs.

    github.com/bnb-chain/... URLs
        Real upstream references, and attribution GPL-3.0 requires.

    core/genesis_alloc.go, go.sum, minified assets
        Encoded data and dependency hashes. Editing them corrupts the data or
        breaks the build.

Words that merely contain the letters bsc - Subscribe, BlobSchedule, dbscheme -
are not BSC references and are left alone.

## Licence

GPL-3.0 for the `cmd/` programs, LGPL-3.0 for the libraries, inherited from
go-ethereum via bnb-chain/bsc. See [COPYING](COPYING) and
[COPYING.LESSER](COPYING.LESSER).

Copyright notices in individual files belong to their original authors.
