// Copyright 2026 WindPay. Modification of the go-ethereum library, GNU LGPL v3.

// Package pqkeys holds the WindPay ML-DSA key rules: which ML-DSA key may sign
// for which account, and which accounts are locked against ECDSA.
//
// The state lives in the Key Registry system contract (WindpayKeyRegistry.sol
// beside this file) at RegistryAddress:
//
//	slot 0  mapping(address => bytes32) keyOf      active key, non-zero = locked
//	slot 1  mapping(address => bytes32) pendingOf  proposed, not yet proven
//
// A key fingerprint is keccak256(alg || pubKey). Its low 20 bytes are the
// account address of a fresh ML-DSA wallet (types.PQAddress), so one hash
// serves both.
//
// Everything here reads storage directly and depends only on the state root,
// which is what makes it safe to use as a consensus rule: every node computes
// the same answer for the same block. The transaction pool and the state
// transition both call CheckSender, so they cannot disagree.
package pqkeys

import (
	"errors"
	"fmt"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
)

// RegistryAddress is where the Key Registry code is installed at
// windpayPQLockBlock. Unused by any other contract on mainnet or testnet.
var RegistryAddress = common.HexToAddress("0x0000000000000000000000000000000000005000")

var (
	// ErrKeyNotAllowed: a type-5 transaction whose key is neither the
	// account's own derived key, nor its active key, nor its pending key.
	ErrKeyNotAllowed = errors.New("pq tx: this ML-DSA key may not sign for this account")
	// ErrAccountLocked: an ECDSA transaction from an account that has an
	// active ML-DSA key.
	ErrAccountLocked = errors.New("account is ML-DSA locked: ECDSA transactions are refused")
)

// KeyActivatedTopic is keccak256("KeyActivated(address,bytes32)"), the event
// the node writes when a pending key becomes active.
var KeyActivatedTopic = crypto.Keccak256Hash([]byte("KeyActivated(address,bytes32)"))

// StateReader is the subset of the state the rules need.
type StateReader interface {
	GetState(common.Address, common.Hash) common.Hash
}

// KeyHash is the fingerprint of an ML-DSA key: keccak256(alg || pubKey).
// It equals the contract's keccak256(abi.encodePacked(uint8 alg, bytes pubKey)).
func KeyHash(alg uint8, pubKey []byte) common.Hash {
	return crypto.Keccak256Hash([]byte{alg}, pubKey)
}

func slot(addr common.Address, index byte) common.Hash {
	var buf [64]byte
	copy(buf[12:32], addr[:])
	buf[63] = index
	return crypto.Keccak256Hash(buf[:])
}

// ActiveSlot and PendingSlot are the storage keys of keyOf[addr] and
// pendingOf[addr].
func ActiveSlot(addr common.Address) common.Hash  { return slot(addr, 0) }
func PendingSlot(addr common.Address) common.Hash { return slot(addr, 1) }

// Active returns the account's active key fingerprint, zero if none.
func Active(db StateReader, addr common.Address) common.Hash {
	return db.GetState(RegistryAddress, ActiveSlot(addr))
}

// Locked reports whether addr has an active ML-DSA key.
func Locked(db StateReader, addr common.Address) bool {
	return Active(db, addr) != (common.Hash{})
}

// CheckSender decides whether a type-5 transaction from `from`, signed by the
// key with fingerprint keyHash, is allowed. The signature itself has already
// been verified by the signer.
//
// Before the lock fork (lockActive false) only fresh ML-DSA wallets exist: the
// key must derive the address.
//
// From the lock fork:
//
//	account has an active key   -> keyHash must be it, or the pending key
//	                               (rotation: activate)
//	no active key               -> the derived key is allowed (fresh wallet),
//	                               or the pending key (activate: lock begins)
//	anything else               -> ErrKeyNotAllowed
//
// activate is true when the caller must call Activate after the transaction
// has passed all other checks.
func CheckSender(db StateReader, lockActive bool, from common.Address, keyHash common.Hash) (activate bool, err error) {
	derived := common.BytesToAddress(keyHash[12:]) == from
	if !lockActive {
		if derived {
			return false, nil
		}
		return false, fmt.Errorf("%w: address %v", ErrKeyNotAllowed, from.Hex())
	}
	active := Active(db, from)
	if active != (common.Hash{}) {
		if keyHash == active {
			return false, nil
		}
	} else if derived {
		return false, nil
	}
	if pending := db.GetState(RegistryAddress, PendingSlot(from)); pending != (common.Hash{}) && keyHash == pending {
		return true, nil
	}
	return false, fmt.Errorf("%w: address %v", ErrKeyNotAllowed, from.Hex())
}

// StateWriter is the subset of the state Activate needs.
type StateWriter interface {
	StateReader
	SetState(common.Address, common.Hash, common.Hash) common.Hash
}

// Activate makes keyHash the active key of addr and clears its pending key.
// It returns the log topics and data of the KeyActivated event, for the
// caller to add to the transaction's logs.
func Activate(db StateWriter, addr common.Address, keyHash common.Hash) (topics []common.Hash, data []byte) {
	db.SetState(RegistryAddress, ActiveSlot(addr), keyHash)
	db.SetState(RegistryAddress, PendingSlot(addr), common.Hash{})
	return []common.Hash{KeyActivatedTopic, common.BytesToHash(addr[:])}, keyHash.Bytes()
}
