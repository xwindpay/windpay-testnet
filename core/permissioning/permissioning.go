// Package permissioning resolves the Windpay account blocklist from chain state.
//
// The blocklist is held by the GethAccountPermissioning contract. This package
// reads that contract's storage slots directly instead of making an EVM call:
// one trie lookup per address, no EVM re-entrancy from inside transaction
// validation, and an answer that depends only on the state root.
//
// That last property is what makes this usable in consensus. From
// WindpayBlocklistBlock onwards IsBlocked is called from core/state_transition
// as well as from the transaction pool, so every node MUST reach the identical
// answer from the identical state. Nothing here may depend on wall-clock time,
// on node configuration beyond the contract address, or on anything else that
// can differ between nodes -- blockTime is a parameter for exactly that reason
// and must always be the timestamp of the block being built or validated.
//
// Everything here FAILS OPEN. No contract configured, no state, the contract
// paused, a slot that cannot be read -- all of these allow the transaction. A
// payment chain that keeps producing blocks with the rule temporarily inactive
// is recoverable; a chain that halts because a storage read went wrong is not.
//
// Storage layout, verified against the deployed contract:
//
//	slot 0  address  owner
//	slot 1  mapping  admins
//	slot 2  mapping  _records
//	slot 3  array    _blockedList
//	slot 4  mapping  _blockedListIndex
//	slot 5  bool     paused
//
// _records[addr] is a BlockRecord whose first slot packs, from the least
// significant byte upward: isBlocked (1 byte), blockedAt (8), expiresAt (8).
package permissioning

import (
	"encoding/binary"
	"os"
	"sync/atomic"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/log"
)

// EnvContract names the variable carrying the blocklist contract address.
const EnvContract = "WINDPAY_PERMISSIONING_CONTRACT"

const (
	ownerSlot   byte = 0
	recordsSlot byte = 2
	pausedSlot  byte = 5
)

// StateReader is the only thing this package needs from state. Declaring it
// here rather than importing core/state keeps this package a leaf, so both core
// and core/txpool can depend on it without an import cycle.
type StateReader interface {
	GetState(common.Address, common.Hash) common.Hash
}

var contract atomic.Pointer[common.Address]

func init() {
	v := os.Getenv(EnvContract)
	if v == "" {
		return
	}
	if !common.IsHexAddress(v) {
		log.Warn("Ignoring malformed permissioning contract address", "env", EnvContract, "value", v)
		return
	}
	addr := common.HexToAddress(v)
	contract.Store(&addr)
	log.Info("Account permissioning enabled", "contract", addr)
}

// SetContract configures the blocklist contract, overriding the environment.
// Passing the zero address disables the feature.
func SetContract(addr common.Address) {
	if addr == (common.Address{}) {
		contract.Store(nil)
		return
	}
	contract.Store(&addr)
}

// Contract returns the configured address, or the zero address when disabled.
func Contract() common.Address {
	if c := contract.Load(); c != nil {
		return *c
	}
	return common.Address{}
}

// Enabled reports whether a blocklist contract has been configured.
func Enabled() bool { return contract.Load() != nil }

// Owner returns the blocklist contract's owner, read from slot 0, or the zero
// address when unknown. Verified against the deployed contract: slot 0 holds
// `address public owner`.
func Owner(db StateReader) common.Address {
	c := contract.Load()
	if c == nil || db == nil {
		return common.Address{}
	}
	word := db.GetState(*c, common.Hash{31: ownerSlot})
	return common.BytesToAddress(word[12:])
}

// IsBlocked reports whether addr is currently blocked according to the contract,
// as of blockTime. It returns false whenever the answer is not knowable -- no
// contract configured, no state, or the contract paused -- so an absent or
// broken blocklist can never stop a node from accepting transactions.
//
// blockTime MUST be the timestamp of the block being built or validated, never
// time.Now(): from WindpayBlocklistBlock this decides block validity, and two
// nodes answering from different clocks would split the chain.
//
// This is the only implementation. The transaction pool and the consensus rule
// in core/state_transition both call it, so they cannot drift apart.
func IsBlocked(db StateReader, addr common.Address, blockTime uint64) bool {
	c := contract.Load()
	if c == nil || db == nil {
		return false
	}

	// The contract's own checkTransaction() allows everything while paused.
	// Mirror that here so the node and the contract never disagree.
	if db.GetState(*c, common.Hash{31: pausedSlot}) != (common.Hash{}) {
		return false
	}

	// Break glass. The owner is the only account that can call unblockAddress()
	// or pause(), and both are transactions -- so if the owner were ever blocked
	// the fix would sit behind the fault it has to repair, permanently. The
	// contract's checkTransaction() has no such exception; this is a deliberate,
	// deterministic divergence, read from slot 0 of the same state as everything
	// else, so every node reaches the same answer.
	if owner := Owner(db); owner != (common.Address{}) && owner == addr {
		return false
	}

	key := crypto.Keccak256Hash(
		common.LeftPadBytes(addr.Bytes(), 32),
		common.LeftPadBytes([]byte{recordsSlot}, 32),
	)
	word := db.GetState(*c, key)

	// isBlocked occupies the least significant byte of the packed slot.
	if word[31] == 0 {
		return false
	}

	// expiresAt sits above isBlocked and blockedAt; 0 means a permanent block.
	expiresAt := binary.BigEndian.Uint64(word[15:23])
	if expiresAt != 0 && blockTime >= expiresAt {
		return false
	}
	return true
}
