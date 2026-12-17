# Windpay changes to this node source

Forked from bnb-chain/bsc at commit `c5533ab5b7244dc474add10740834417a2c605d7`
(2026-08-13). GPL-3.0 requires a modified version to state what was changed.
This file is that statement.

## 1. BreatheBlockInterval — params/protocol_params.go

    - BreatheBlockInterval uint64 = 24 * 3600
    + BreatheBlockInterval uint64 = 600

Upstream recalculates the validator set once per UTC day, which makes every
staking question on a testnet take a day to answer. Shortened to 10 minutes so a
set update can be observed directly. Only the trigger interval changes — the
election logic, staking rules and slashing thresholds are untouched.

**A mainnet build must restore `24 * 3600`.** Never run a mainnet node from
this testnet source; use the windpay-node-mainnet repository.

## 2. cmd/blsproof — new command

Produces a BLS proof-of-possession for a validator's vote address in the form
`StakeHub.createValidator` expects.

## 3. BSC/BNB renamed to Windpay/WIND

The chain is Windpay, so the source says Windpay. 580 Windpay identifiers now
exist where BSC/BNB names were.

### Files and directories renamed

    eth/protocols/bsc/                      -> eth/protocols/windpay/
    eth/handler_bsc.go                      -> eth/handler_windpay.go
    eth/handler_bsc_test.go                 -> eth/handler_windpay_test.go
    core/filtermaps/checkpoints_bsc_mainnet.json -> checkpoints_windpay_mainnet.json
    core/filtermaps/checkpoints_bsc_chapel.json  -> checkpoints_windpay_chapel.json

### Deleted

    tests/truffle/   the whole directory, including the three renamed files above

    CHANGELOG.md    BNB Chain's own release history, not this project's.

## 4. Account freezing — core/permissioning, core/state_transition.go, core/txpool

A frozen address cannot **send** transactions. Sending **to** it stays valid, so
freezing a contract never takes it off the chain for its other users.

      + core/permissioning/permissioning.go          storage reader for the freeze list
      + core/permissioning/permissioning_test.go
      + core/permissioning/permissioning_owner_test.go
      + core/blocklist_consensus_test.go
        core/state_transition.go                     preCheck(): the consensus rule
        core/txpool/legacypool/legacypool.go         validateTx(): the same check in the pool
        core/error.go                                ErrAccountBlocked
        params/config.go                             windpayBlocklistBlock

Until `windpayBlocklistBlock` this was transaction-pool policy only. From that
block it is a consensus rule: a block containing a transaction from a frozen
sender is invalid. The pool and the state transition call the same function, with
the block's own timestamp, so they cannot disagree.

The node reads the contract's storage slots directly, not through an EVM call.
The answer then depends only on the state root. The contract owner is always
allowed to send, so the transaction that lifts a freeze can never itself be
blocked. The rule fails open: with no contract configured or no state, nothing is
frozen. The v1 address comes from `WINDPAY_PERMISSIONING_CONTRACT`.

## 5. Fee burn lock — core/systemcontracts/windpay_burnlock.go

      + core/systemcontracts/windpay_burnlock.go
        core/systemcontracts/upgrade.go
        params/config.go                             windpayBurnLockBlock

At `windpayBurnLockBlock` the ValidatorSet system contract (`0x…1000`) is
replaced with a build whose fee split is constant: **50 % of every transaction
fee is burned to `0x…dEaD` and 50 % goes to the sealing validator**. The
SystemReward share is 0. `updateParam` no longer accepts `burnRatio`,
`systemRewardBaseRatio` or `systemRewardAntiMEVRatio`; each reverts with
`unknown param`. Governance therefore cannot change the split. Only the code
changes, so storage keeps its layout.

## 6. Name requirement for senders — core/wnsguard

      + core/wnsguard/wnsguard.go
        core/state_transition.go                     preCheck(): the consensus rule
        core/txpool/legacypool/legacypool.go         the same check in the pool
        core/error.go                                ErrWNSNameNotActive
        params/config.go                             windpayWNSGuardBlock

From `windpayWNSGuardBlock` a transaction is valid only if its sender:

- is on the WNSGuardState exemption list (validators, system and service wallets), or
- holds an active name that is not past its expiry plus the grace period, or
- is sending the transaction **to the name registrar**, so that a new wallet can
  register its first name.

A nameless sender cannot create a contract. The check sits inside
`!SkipTransactionChecks`, so `eth_call` and `eth_estimateGas` are unaffected.
The rule reads WNSGuardState storage directly (`WINDPAY_WNS_GUARD_CONTRACT`).
`WINDPAY_WNS_EMERGENCY` names one address that is always allowed, so the switch
that disables the rule can never be locked behind it. Every node must carry the
same two values.

## 7. ML-DSA post-quantum transactions — core/types/tx_pq.go, core/pqkeys

      + core/types/tx_pq.go, tx_pq_test.go           transaction type 5
      + core/pqkeys/pqkeys.go, pqkeys_test.go        Key Registry rules
      + core/pqkeys/WindpayKeyRegistry.sol           Key Registry source
      + core/systemcontracts/windpay_pqlock.go, windpay_pqlock_code.hex
      + cmd/pqtx                                     key generation and sending tool
        core/types/transaction.go, transaction_signing.go, transaction_marshalling.go, receipt.go
        core/state_transition.go, core/txpool/validation.go, core/txpool/errors.go
        core/vm/contracts.go                         ecrecover rule for locked accounts
        consensus/parlia/parlia.go                   a type-5 tx is never a system tx
        internal/ethapi/api.go                       pqAlg, pqPublicKey, pqSignature in RPC output
        params/config.go, params/protocol_params.go  windpayPQBlock, windpayPQLockBlock, WindpayPQSigByteGas
        go.mod, go.sum                               github.com/cloudflare/circl

Type `0x05` is a typed transaction signed with **ML-DSA** (NIST FIPS 204):
ML-DSA-44 (`alg 1`) or ML-DSA-65 (`alg 2`). It carries `from`, `alg`, the
public key and the signature instead of `v`, `r` and `s`. The signature is over
`keccak256(0x05 || rlp(all fields except the signature))`, with the FIPS 204
context string `windpay-tx-v1`. A new ML-DSA wallet's address is
`keccak256(alg || publicKey)[12:]`. The public key and signature bytes cost
**2 gas each**.

At `windpayPQLockBlock` the Key Registry is installed at `0x…5000`. An existing
account calls `propose(alg, publicKey)`, then sends one type-5 transaction signed
with that key. The node then activates the key, and from that block the account is
**locked**. Its ECDSA transactions are refused, and `ecrecover` returns nothing
for its address. The node is the only writer of the active-key mapping.

Documentation: https://explorer.windpay.org/docs/quantum-safe/overview

## What was deliberately NOT renamed, and why

### The wire protocol name

    eth/protocols/windpay/protocol.go:  const ProtocolName = "bsc"

This string is exchanged between peers to agree they speak the same protocol. A
node built with a different value cannot peer with the running validators, which
would halt the chain. The package was renamed; this one string was not.

### StakeHub ABI identifiers

An earlier version of this note claimed three names could not be renamed:

    consensus/parlia/abi.go:  PooledBNB, minSelfDelegationBNB, minDelegationBNBChange

That was wrong, and they have since been renamed to the Wind spellings the
deployed contracts actually expose. Parlia packs exactly fourteen methods
through this ABI:

    addNodeIDs            getValidatorElectionInfo   maxElectedValidators
    deposit               getValidators              removeNodeIDs
    distributeFinalityReward   init                  slash
    getMiningValidators   initialize                 updateValidatorSetV2
    getNodeIDs
    getTurnLength

Those fourteen are matched by selector against the contracts on chain 5552040
and must not change. None of the three names above is among them - they were
unused declarations, and the file had drifted out of step with the contracts
after the rename fork at block 271500 renamed them to getPooledWind,
minSelfDelegationWind and minDelegationWindChange.

### Upstream URLs

226 references to `github.com/bnb-chain/...` are left intact. They point at real
upstream repositories and are required attribution under GPL-3.0.

An earlier pass of this rename mangled them — `bsc-genesis-contract` became
`windpay-genesis-contract`, a repository that does not exist. All 155 were
restored. Protect whole URLs, not just the organisation name.

### Words that merely contain the letters "bsc"

1853 occurrences, none of them BSC references:

    Subscribe, Subscription, unsubscribe   su-bscr-ibe
    subscoping                             su-bsc-oping
    BlobSchedule, BlobScheduleConfig       Blob-Sc-hedule
    dbscheme                               d-bsc-heme
    vbscript                               v-bsc-ript
    bsCount                                bs-Count
    BscScan                                a real external product

An earlier pass collapsed `subscri` and `Subscri` to a single case, turning
`Unsubscribe` into `UnSubscribe`. The build caught it; the tree was restored from
git and the rename redone with case-separate protection.

### Files holding encoded data, not text

    core/genesis_alloc.go              encoded genesis allocation blobs
    crypto/secp256k1/.../wycheproof/   crypto test vectors
    crypto/keccak/testdata/            compressed test data
    graphql/.../*.min.js, *.min.css    minified third-party bundles
    signer/fourbyte/4byte.json         third-party signature database

Editing these would corrupt them. `core/genesis_alloc.go` needed its two
variable names changed so the code still compiled; only the identifiers were
touched, and the encoded payload was verified byte-identical afterwards
(md5 `57d1624f031b2bcaa3bb1ab6ea7cef7b` before and after).

## Verification

This source is the exact source of the image the testnet nodes run
(`windpay/node:testnet-pq1`). No file in it changed after that image was built. Built from
this repository with `docker build .`, a node initialises
`config/genesis.json` to the same genesis hash as the live chain, and it reports
every fork in the schedule above.

The tests for each rule are part of the tree:

    go test ./core/permissioning/ ./core/pqkeys/ ./core/wnsguard/
    go test ./core/types/ -run PQ
    go test ./core/ -run 'Blocklist'

A static build needs `g++` and `CGO_CFLAGS="-O -D__BLST_PORTABLE__"`; see the
Dockerfile.

## Rebuilding the image from this source

    docker build -t windpay/node:local .

`Dockerfile.windpay` builds the same binary into the image layout the production
nodes use (root, `ENTRYPOINT ["geth"]`, no entrypoint script).
