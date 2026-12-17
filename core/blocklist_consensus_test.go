package core

import (
	"encoding/binary"
	"errors"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/permissioning"
	"github.com/ethereum/go-ethereum/core/state"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/core/vm"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/params"
	"github.com/holiman/uint256"
)

// These tests cover the consensus half of the account blocklist: the check in
// preCheck that makes a block containing a transaction from a blocked sender
// invalid. core/permissioning's own tests cover the storage decoding; what is
// proved here is that the rule is wired into transaction validation, that it
// is gated on WindpayBlocklistBlock, and that it applies to the SENDER ONLY.

var (
	blContract = common.HexToAddress("0xE331898d7658B248be8BdCA7c52FE70515aAEA20")
	blOwner    = common.HexToAddress("0xf4156E76902430bcBC1aa71d4b970f88b03ea348")
	blSender   = common.HexToAddress("0x1111111111111111111111111111111111111111")
	blVictim   = common.HexToAddress("0x2222222222222222222222222222222222222222")
)

const (
	blOwnerSlot   byte = 0
	blRecordsSlot byte = 2
	blPausedSlot  byte = 5
)

// blRecordSlot mirrors Solidity's keccak256(abi.encode(key, p)) for
// _records[addr] at declaration slot 2.
func blRecordSlot(addr common.Address) common.Hash {
	return crypto.Keccak256Hash(
		common.LeftPadBytes(addr.Bytes(), 32),
		common.LeftPadBytes([]byte{blRecordsSlot}, 32),
	)
}

// blPackRecord builds the first slot of a BlockRecord the way Solidity packs
// it: isBlocked in the least significant byte, then blockedAt, then expiresAt.
func blPackRecord(isBlocked bool, blockedAt, expiresAt uint64) common.Hash {
	var w common.Hash
	if isBlocked {
		w[31] = 1
	}
	binary.BigEndian.PutUint64(w[23:31], blockedAt)
	binary.BigEndian.PutUint64(w[15:23], expiresAt)
	return w
}

// blConfig is TestChainConfig with the blocklist fork set where the caller asks.
// A nil forkBlock leaves the rule unconfigured, which is the state of a chain
// that has not scheduled it.
func blConfig(forkBlock *big.Int) *params.ChainConfig {
	cfg := *params.TestChainConfig
	cfg.WindpayBlocklistBlock = forkBlock
	return &cfg
}

// blockedState returns a fresh state in which `blocked` is permanently blocked
// and blOwner is recorded as the contract's owner.
func blockedState(t *testing.T, blocked ...common.Address) *state.StateDB {
	t.Helper()
	sdb, err := state.New(types.EmptyRootHash, state.NewDatabaseForTesting())
	if err != nil {
		t.Fatalf("state.New: %v", err)
	}
	sdb.SetState(blContract, common.Hash{31: blOwnerSlot}, common.BytesToHash(blOwner.Bytes()))
	for _, a := range blocked {
		sdb.SetState(blContract, blRecordSlot(a), blPackRecord(true, 100, 0))
	}
	return sdb
}

// runPreCheck runs exactly the validation that decides whether a transaction
// may be included in a block, and returns its error.
func runPreCheck(cfg *params.ChainConfig, sdb vm.StateDB, blockNum uint64, blockTime uint64, from common.Address, to *common.Address) error {
	blockCtx := vm.BlockContext{
		CanTransfer: func(vm.StateDB, common.Address, *uint256.Int) bool { return true },
		Transfer:    func(vm.StateDB, common.Address, common.Address, *uint256.Int, *params.Rules) {},
		GetHash:     func(uint64) common.Hash { return common.Hash{} },
		BlockNumber: new(big.Int).SetUint64(blockNum),
		Time:        blockTime,
		Difficulty:  new(big.Int),
		BaseFee:     new(big.Int),
		BlobBaseFee: new(big.Int),
		GasLimit:    30_000_000,
	}
	evm := vm.NewEVM(blockCtx, sdb, cfg, vm.Config{})
	msg := &Message{
		From:      from,
		To:        to,
		Nonce:     0,
		Value:     new(uint256.Int),
		GasLimit:  params.TxGas,
		GasPrice:  new(uint256.Int),
		GasFeeCap: new(uint256.Int),
		GasTipCap: new(uint256.Int),
	}
	gp := new(GasPool)
	if err := gp.AddGas(30_000_000); err != nil {
		panic(err)
	}
	return newStateTransition(evm, msg, gp).preCheck()
}

// The rule itself: once the fork block is reached, a transaction from a blocked
// account is rejected, so a block containing it is invalid.
func TestBlocklistRejectsBlockedSender(t *testing.T) {
	permissioning.SetContract(blContract)
	defer permissioning.SetContract(common.Address{})

	err := runPreCheck(blConfig(big.NewInt(100)), blockedState(t, blSender), 100, 1_000_000, blSender, &blVictim)
	if !errors.Is(err, ErrAccountBlocked) {
		t.Fatalf("blocked sender was accepted into a block: err = %v, want %v", err, ErrAccountBlocked)
	}
}

// Option A, the operator's decision: blocking stops an account from SENDING and
// nothing else. Sending TO a blocked address stays valid, so blocking a contract
// address can never take that contract off the chain for everybody else, and a
// blocked account can still be paid.
func TestBlocklistAllowsSendingToBlockedRecipient(t *testing.T) {
	permissioning.SetContract(blContract)
	defer permissioning.SetContract(common.Address{})

	// blVictim is blocked; blSender is not. blSender pays blVictim.
	if err := runPreCheck(blConfig(big.NewInt(100)), blockedState(t, blVictim), 100, 1_000_000, blSender, &blVictim); err != nil {
		t.Fatalf("payment to a blocked recipient was rejected: %v", err)
	}
}

// Before the fork block the rule is pool policy only. Historical blocks must
// replay under the rules they were produced with, or every node resyncing the
// chain would reject its own history.
func TestBlocklistInactiveBeforeForkBlock(t *testing.T) {
	permissioning.SetContract(blContract)
	defer permissioning.SetContract(common.Address{})

	cfg := blConfig(big.NewInt(100))
	if err := runPreCheck(cfg, blockedState(t, blSender), 99, 1_000_000, blSender, &blVictim); err != nil {
		t.Fatalf("block 99 is before the fork block but the tx was rejected: %v", err)
	}
	// And exactly at the fork block it is in force: the comparison is <=, not <.
	if err := runPreCheck(cfg, blockedState(t, blSender), 100, 1_000_000, blSender, &blVictim); !errors.Is(err, ErrAccountBlocked) {
		t.Fatalf("the fork block itself must be covered: err = %v", err)
	}
}

// A chain that never schedules the fork is unaffected, even with a contract
// configured on the node.
func TestBlocklistUnscheduledForkIsInert(t *testing.T) {
	permissioning.SetContract(blContract)
	defer permissioning.SetContract(common.Address{})

	if err := runPreCheck(blConfig(nil), blockedState(t, blSender), 1_000_000, 1_000_000, blSender, &blVictim); err != nil {
		t.Fatalf("no fork block configured but the tx was rejected: %v", err)
	}
}

// A node with no contract configured must block nobody, whatever is in state.
// This is what keeps the chain alive if the feature is ever withdrawn.
func TestBlocklistFailsOpenWithoutContract(t *testing.T) {
	permissioning.SetContract(common.Address{})

	if err := runPreCheck(blConfig(big.NewInt(100)), blockedState(t, blSender), 100, 1_000_000, blSender, &blVictim); err != nil {
		t.Fatalf("no contract configured but the tx was rejected: %v", err)
	}
}

// Pausing the contract releases everyone. The contract's own checkTransaction
// returns allowed=true while paused, and consensus must agree: this is the
// chain-wide off switch.
func TestBlocklistPausedContractReleasesEveryone(t *testing.T) {
	permissioning.SetContract(blContract)
	defer permissioning.SetContract(common.Address{})

	sdb := blockedState(t, blSender)
	sdb.SetState(blContract, common.Hash{31: blPausedSlot}, common.Hash{31: 1})

	if err := runPreCheck(blConfig(big.NewInt(100)), sdb, 100, 1_000_000, blSender, &blVictim); err != nil {
		t.Fatalf("contract paused but the tx was rejected: %v", err)
	}
}

// Break glass. unblockAddress() and pause() are both transactions from the
// owner, so a blocked owner would leave the chain with no way back.
func TestBlocklistOwnerCanAlwaysSend(t *testing.T) {
	permissioning.SetContract(blContract)
	defer permissioning.SetContract(common.Address{})

	if err := runPreCheck(blConfig(big.NewInt(100)), blockedState(t, blOwner), 100, 1_000_000, blOwner, &blContract); err != nil {
		t.Fatalf("the blocklist owner was blocked; the unblock tx can never be sent: %v", err)
	}
}

// A timed block must lift itself by block timestamp, not by any node's clock.
func TestBlocklistExpiryUsesBlockTime(t *testing.T) {
	permissioning.SetContract(blContract)
	defer permissioning.SetContract(common.Address{})

	const expires = 2_000_000
	newState := func() *state.StateDB {
		sdb := blockedState(t)
		sdb.SetState(blContract, blRecordSlot(blSender), blPackRecord(true, 1000, expires))
		return sdb
	}
	cfg := blConfig(big.NewInt(100))

	if err := runPreCheck(cfg, newState(), 100, expires-1, blSender, &blVictim); !errors.Is(err, ErrAccountBlocked) {
		t.Errorf("one second before expiry the account must still be blocked: err = %v", err)
	}
	if err := runPreCheck(cfg, newState(), 100, expires, blSender, &blVictim); err != nil {
		t.Errorf("at expiry the block must have lifted: %v", err)
	}
}

// eth_call and eth_estimateGas run with SkipTransactionChecks. A blocked account
// must still be able to estimate gas, or a wallet cannot even show it a balance
// screen or build the transaction that asks to be unblocked.
func TestBlocklistDoesNotBreakEthCall(t *testing.T) {
	permissioning.SetContract(blContract)
	defer permissioning.SetContract(common.Address{})

	blockCtx := vm.BlockContext{
		CanTransfer: func(vm.StateDB, common.Address, *uint256.Int) bool { return true },
		Transfer:    func(vm.StateDB, common.Address, common.Address, *uint256.Int, *params.Rules) {},
		GetHash:     func(uint64) common.Hash { return common.Hash{} },
		BlockNumber: big.NewInt(100),
		Time:        1_000_000,
		Difficulty:  new(big.Int),
		BaseFee:     new(big.Int),
		BlobBaseFee: new(big.Int),
		GasLimit:    30_000_000,
	}
	evm := vm.NewEVM(blockCtx, blockedState(t, blSender), blConfig(big.NewInt(100)), vm.Config{})
	msg := &Message{
		From:                  blSender,
		To:                    &blVictim,
		Value:                 new(uint256.Int),
		GasLimit:              params.TxGas,
		GasPrice:              new(uint256.Int),
		GasFeeCap:             new(uint256.Int),
		GasTipCap:             new(uint256.Int),
		SkipNonceChecks:       true,
		SkipTransactionChecks: true,
	}
	gp := new(GasPool)
	if err := gp.AddGas(30_000_000); err != nil {
		panic(err)
	}
	if err := newStateTransition(evm, msg, gp).preCheck(); err != nil {
		t.Fatalf("eth_call from a blocked account was rejected: %v", err)
	}
}
