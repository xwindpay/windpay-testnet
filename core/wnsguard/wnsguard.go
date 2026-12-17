// Package wnsguard answers one question for the node: may this account send a
// transaction? The answer comes from the WNSGuardState contract's storage,
// read directly out of chain state rather than through an EVM call -- one trie
// lookup per address, no EVM re-entrancy from inside transaction validation,
// and an answer that depends only on the state root.
//
// That last property is what makes this usable in consensus. core/permissioning
// uses the same technique but is deliberately pool-only ("nodes are permitted to
// disagree about what they admit"); this package is called from
// core/state_transition too, so every node must reach the identical answer from
// the identical state. Nothing here may depend on wall-clock time, node config
// beyond the contract address, or anything else that can differ between nodes.
//
// Storage layout, fixed for the life of the contract (see WNSGuardState.sol):
//
//	slot 0  mapping(address => bytes32)  activeName
//	slot 1  mapping(address => uint64)   nameExpiresAt
//	slot 2  mapping(address => bool)     exempt
//	slot 3  uint256                      gracePeriod   (seconds)
//	slot 4  uint256                      guardEnabled  (0 = off, 1 = on)
//	slot 5  address                      registrar
//
// Everything here FAILS OPEN. No contract configured, no state, the guard
// switched off, a slot that cannot be read -- all of these allow the
// transaction. A payment chain that keeps producing blocks with the rule
// temporarily inactive is recoverable; a chain that halts because a storage
// read went wrong is not.
package wnsguard

import (
	"encoding/binary"
	"os"
	"sync/atomic"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/log"
)

// EnvContract names the variable carrying the WNSGuardState address.
const EnvContract = "WINDPAY_WNS_GUARD_CONTRACT"

// EnvEmergency names an address that is ALWAYS permitted, whatever the contract
// says. It exists because the switch that turns this rule off --
// setGuardEnabled(false) -- is itself a transaction: if governance were ever
// blocked by the rule, the off switch would sit behind the fault it has to
// fix. This address is read from node configuration and never from chain state,
// so no contract bug and no storage corruption can take it away.
//
// Every node must be configured with the SAME value, or they will disagree in
// consensus. Treat it as part of the release, not as a per-node setting.
const EnvEmergency = "WINDPAY_WNS_EMERGENCY"

const (
	activeNameSlot   byte = 0
	nameExpiresSlot  byte = 1
	exemptSlot       byte = 2
	gracePeriodSlot  byte = 3
	guardEnabledSlot byte = 4
	registrarSlot    byte = 5
)

// StateReader is the only thing this package needs from state. Declaring it
// here rather than importing core/state keeps this package a leaf, so core,
// core/txpool and core/vm can all depend on it without an import cycle.
type StateReader interface {
	GetState(common.Address, common.Hash) common.Hash
}

var (
	contract  atomic.Pointer[common.Address]
	emergency atomic.Pointer[common.Address]
)

func init() {
	if v := os.Getenv(EnvContract); v != "" {
		if common.IsHexAddress(v) {
			addr := common.HexToAddress(v)
			contract.Store(&addr)
			log.Info("WNS guard enabled", "contract", addr)
		} else {
			log.Warn("Ignoring malformed WNS guard contract address", "env", EnvContract, "value", v)
		}
	}
	if v := os.Getenv(EnvEmergency); v != "" {
		if common.IsHexAddress(v) {
			addr := common.HexToAddress(v)
			emergency.Store(&addr)
			log.Info("WNS guard emergency address configured", "address", addr)
		} else {
			log.Warn("Ignoring malformed WNS emergency address", "env", EnvEmergency, "value", v)
		}
	}
}

// SetContract configures the guard contract, overriding the environment.
// The zero address disables the feature entirely.
func SetContract(addr common.Address) {
	if addr == (common.Address{}) {
		contract.Store(nil)
		return
	}
	contract.Store(&addr)
}

// SetEmergency configures the always-permitted address, overriding the
// environment. The zero address removes it.
func SetEmergency(addr common.Address) {
	if addr == (common.Address{}) {
		emergency.Store(nil)
		return
	}
	emergency.Store(&addr)
}

// Contract returns the configured address, or the zero address when disabled.
func Contract() common.Address {
	if c := contract.Load(); c != nil {
		return *c
	}
	return common.Address{}
}

// Emergency returns the always-permitted address, or the zero address.
func Emergency() common.Address {
	if e := emergency.Load(); e != nil {
		return *e
	}
	return common.Address{}
}

// Enabled reports whether a guard contract has been configured on this node.
// It says nothing about guardEnabled in the contract itself.
func Enabled() bool { return contract.Load() != nil }

// mapSlot is the storage key of mapping[addr] for a mapping declared at slot.
// Solidity: keccak256(abi.encode(key, slot)).
func mapSlot(addr common.Address, slot byte) common.Hash {
	return crypto.Keccak256Hash(
		common.LeftPadBytes(addr.Bytes(), 32),
		common.LeftPadBytes([]byte{slot}, 32),
	)
}

// valueSlot is the storage key of a plain (non-mapping) variable at slot.
func valueSlot(slot byte) common.Hash {
	return common.Hash{31: slot}
}

// GuardActive reports whether the contract's own guardEnabled flag is set.
// A node with no contract configured, or no state, reports false.
func GuardActive(db StateReader) bool {
	c := contract.Load()
	if c == nil || db == nil {
		return false
	}
	return db.GetState(*c, valueSlot(guardEnabledSlot)) != (common.Hash{})
}

// Registrar returns the registrar address recorded in slot 5, or the zero
// address when unknown. A nameless account is allowed to reach this contract so
// that it can register a name in the first place -- without that exception the
// rule would be a trap with no way out.
func Registrar(db StateReader) common.Address {
	c := contract.Load()
	if c == nil || db == nil {
		return common.Address{}
	}
	word := db.GetState(*c, valueSlot(registrarSlot))
	return common.BytesToAddress(word[12:])
}

// IsExempt reports whether addr is on the pass list (slot 2). Validator signing
// wallets, system contracts, the faucet, the on-ramp operator and the treasury
// live here. If this is wrong for a validator, that validator cannot send its
// system transactions and the chain stops -- so the list is verified with
// isExempt() before the fork block, never assumed.
func IsExempt(db StateReader, addr common.Address) bool {
	c := contract.Load()
	if c == nil || db == nil {
		return false
	}
	return db.GetState(*c, mapSlot(addr, exemptSlot)) != (common.Hash{})
}

// MayTransact mirrors WNSGuardState.mayTransact exactly. The contract keeps
// that function so the two implementations can be diffed against each other;
// if they ever disagree, this one decides what the chain does, which is why it
// is the one with tests.
//
// blockTime MUST be the timestamp of the block being built or validated, never
// time.Now(). Wall-clock time would let two nodes validating the same block at
// different moments reach different answers, which splits the chain.
func MayTransact(db StateReader, addr common.Address, blockTime uint64) bool {
	c := contract.Load()
	if c == nil || db == nil {
		return true // not configured: fail open
	}

	// Break glass. Checked before anything that reads chain state, so it still
	// works when the contract is misconfigured, paused or corrupt.
	if e := emergency.Load(); e != nil && *e == addr {
		return true
	}

	// guardEnabled == 0: the rule is dormant.
	if db.GetState(*c, valueSlot(guardEnabledSlot)) == (common.Hash{}) {
		return true
	}

	// Pass list.
	if db.GetState(*c, mapSlot(addr, exemptSlot)) != (common.Hash{}) {
		return true
	}

	// No active name at all.
	if db.GetState(*c, mapSlot(addr, activeNameSlot)) == (common.Hash{}) {
		return false
	}

	// Name present: still inside expiry + grace?
	// A uint64 mapping value is right-aligned in its own slot.
	expWord := db.GetState(*c, mapSlot(addr, nameExpiresSlot))
	expiresAt := binary.BigEndian.Uint64(expWord[24:32])

	graceWord := db.GetState(*c, valueSlot(gracePeriodSlot))
	grace := binary.BigEndian.Uint64(graceWord[24:32])

	// Overflow guard: a nonsense gracePeriod must not wrap and lock everyone out.
	deadline := expiresAt + grace
	if deadline < expiresAt {
		return true
	}
	return blockTime <= deadline
}

// Allowed is what the call sites use. It permits a transaction when the sender
// may transact at all, or when the sender is reaching the registrar to claim a
// name. `to` is nil for contract creation, which a nameless account may not do.
func Allowed(db StateReader, sender common.Address, to *common.Address, blockTime uint64) bool {
	if MayTransact(db, sender, blockTime) {
		return true
	}
	if to == nil {
		return false
	}
	reg := Registrar(db)
	return reg != (common.Address{}) && *to == reg
}
