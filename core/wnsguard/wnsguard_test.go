package wnsguard

import (
	"encoding/binary"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
)

var (
	guardAddr = common.HexToAddress("0x3CF52445e511326549618642eDd58B94B3EC8A67")
	regAddr   = common.HexToAddress("0xD9A3566E11dc5AFaabe507308e99f74eD0Bf9Bf7")
	alice     = common.HexToAddress("0x1111111111111111111111111111111111111111")
	bob       = common.HexToAddress("0x2222222222222222222222222222222222222222")
	rescue    = common.HexToAddress("0x9999999999999999999999999999999999999999")
	someName  = common.HexToHash("0xbbd38c63fe9c1f1f348e38f841ea594934c1d79d2ed58bc59c895579c3d0eec1")
)

// fakeState is a storage map for one contract. Anything not written reads as
// zero, which is exactly how an EVM account behaves.
type fakeState map[common.Hash]common.Hash

func (f fakeState) GetState(addr common.Address, key common.Hash) common.Hash {
	if addr != guardAddr {
		return common.Hash{}
	}
	return f[key]
}

func uint64Hash(v uint64) common.Hash {
	var h common.Hash
	binary.BigEndian.PutUint64(h[24:32], v)
	return h
}

// newState builds a guard whose switch is on and whose grace period is 10 days,
// matching what is deployed on testnet.
func newState() fakeState {
	s := fakeState{}
	s[valueSlot(guardEnabledSlot)] = common.Hash{31: 1}
	s[valueSlot(gracePeriodSlot)] = uint64Hash(864000) // 10 days
	s[valueSlot(registrarSlot)] = common.BytesToHash(regAddr.Bytes())
	return s
}

func (f fakeState) giveName(addr common.Address, expiresAt uint64) {
	f[mapSlot(addr, activeNameSlot)] = someName
	f[mapSlot(addr, nameExpiresSlot)] = uint64Hash(expiresAt)
}

func (f fakeState) setExempt(addr common.Address) {
	f[mapSlot(addr, exemptSlot)] = common.Hash{31: 1}
}

// configure points the package at the fake guard and clears the emergency
// address, then restores both when the test ends.
func configure(t *testing.T) {
	t.Helper()
	prevC, prevE := Contract(), Emergency()
	SetContract(guardAddr)
	SetEmergency(common.Address{})
	t.Cleanup(func() {
		SetContract(prevC)
		SetEmergency(prevE)
	})
}

// ---------------------------------------------------------------- fail-open

func TestFailsOpenWhenNotConfigured(t *testing.T) {
	prev := Contract()
	SetContract(common.Address{})
	t.Cleanup(func() { SetContract(prev) })

	if Enabled() {
		t.Fatal("Enabled() must be false with no contract configured")
	}
	if !MayTransact(newState(), alice, 1000) {
		t.Fatal("an unconfigured node must allow everything")
	}
}

func TestFailsOpenWithNilState(t *testing.T) {
	configure(t)
	if !MayTransact(nil, alice, 1000) {
		t.Fatal("a nil state reader must allow, never block")
	}
}

func TestFailsOpenWhenGuardDisabled(t *testing.T) {
	configure(t)
	s := newState()
	s[valueSlot(guardEnabledSlot)] = common.Hash{} // switch off
	if !MayTransact(s, alice, 1000) {
		t.Fatal("guardEnabled == 0 must allow a nameless account")
	}
}

// -------------------------------------------------------------- break glass

func TestEmergencyAddressAlwaysAllowed(t *testing.T) {
	configure(t)
	SetEmergency(rescue)

	s := newState() // guard on, rescue has no name and is not exempt
	if MayTransact(s, alice, 1000) {
		t.Fatal("precondition: a nameless account should be blocked here")
	}
	if !MayTransact(s, rescue, 1000) {
		t.Fatal("the emergency address must always be allowed")
	}
}

func TestEmergencyWorksEvenWithCorruptState(t *testing.T) {
	configure(t)
	SetEmergency(rescue)

	// Every slot garbage: the emergency check must not depend on reading any
	// of it, because the whole point is to survive a broken contract.
	s := fakeState{}
	s[valueSlot(guardEnabledSlot)] = common.HexToHash("0xdeadbeef")
	if !MayTransact(s, rescue, 1<<62) {
		t.Fatal("the emergency address must survive corrupt storage")
	}
}

// ------------------------------------------------------------- the main rule

func TestNamelessAccountIsBlocked(t *testing.T) {
	configure(t)
	if MayTransact(newState(), alice, 1000) {
		t.Fatal("an account with no active name must be blocked when the guard is on")
	}
}

func TestExemptAccountIsAllowed(t *testing.T) {
	configure(t)
	s := newState()
	s.setExempt(alice)
	if !MayTransact(s, alice, 1000) {
		t.Fatal("an exempt account must be allowed with no name")
	}
	if MayTransact(s, bob, 1000) {
		t.Fatal("exempting alice must not exempt bob")
	}
}

func TestNamedAccountWithinExpiry(t *testing.T) {
	configure(t)
	s := newState()
	s.giveName(alice, 10_000)
	if !MayTransact(s, alice, 9_999) {
		t.Fatal("a name that has not expired must be allowed")
	}
	if !MayTransact(s, alice, 10_000) {
		t.Fatal("the expiry second itself must still be allowed")
	}
}

func TestGracePeriodBoundaries(t *testing.T) {
	configure(t)
	s := newState()
	const expires = 10_000
	const grace = 864_000
	s.giveName(alice, expires)

	cases := []struct {
		name      string
		blockTime uint64
		want      bool
	}{
		{"one second before expiry", expires - 1, true},
		{"exactly at expiry", expires, true},
		{"one second into grace", expires + 1, true},
		{"last second of grace", expires + grace, true},
		{"one second past grace", expires + grace + 1, false},
		{"long past grace", expires + grace + 1_000_000, false},
	}
	for _, c := range cases {
		if got := MayTransact(s, alice, c.blockTime); got != c.want {
			t.Errorf("%s: blockTime=%d got %v, want %v", c.name, c.blockTime, got, c.want)
		}
	}
}

func TestExemptBeatsExpiry(t *testing.T) {
	configure(t)
	s := newState()
	s.giveName(alice, 10_000)
	s.setExempt(alice)
	// Years past the grace period: a validator must never be locked out by an
	// expiry it was never meant to be subject to.
	if !MayTransact(s, alice, 10_000+864_000+99_999_999) {
		t.Fatal("an exempt account must ignore expiry entirely")
	}
}

func TestGracePeriodOverflowDoesNotLockOut(t *testing.T) {
	configure(t)
	s := newState()
	s.giveName(alice, 1<<63)
	s[valueSlot(gracePeriodSlot)] = uint64Hash(1 << 63) // sum overflows uint64
	if !MayTransact(s, alice, 1000) {
		t.Fatal("an overflowing gracePeriod must fail open, not lock the account out")
	}
}

// --------------------------------------------------------- registrar escape

func TestNamelessAccountMayReachRegistrar(t *testing.T) {
	configure(t)
	s := newState()

	if got := Registrar(s); got != regAddr {
		t.Fatalf("Registrar() = %s, want %s", got, regAddr)
	}
	to := regAddr
	if !Allowed(s, alice, &to, 1000) {
		t.Fatal("a nameless account must be able to call the registrar to buy a name")
	}
	other := bob
	if Allowed(s, alice, &other, 1000) {
		t.Fatal("a nameless account must not be able to send anywhere else")
	}
	if Allowed(s, alice, nil, 1000) {
		t.Fatal("a nameless account must not be able to deploy a contract")
	}
}

func TestRegistrarEscapeIgnoredWhenUnset(t *testing.T) {
	configure(t)
	s := newState()
	s[valueSlot(registrarSlot)] = common.Hash{} // registrar not set

	zero := common.Address{}
	if Allowed(s, alice, &zero, 1000) {
		t.Fatal("with no registrar configured, sending to the zero address must not be a loophole")
	}
}

func TestAllowedPassesThroughForPermittedSenders(t *testing.T) {
	configure(t)
	s := newState()
	s.giveName(alice, 10_000)
	to := bob
	if !Allowed(s, alice, &to, 9_000) {
		t.Fatal("a named account must be allowed to send anywhere")
	}
}

// -------------------------------------------------------------- slot layout

// The node and the contract must agree on where every value lives. These are
// the exact keys Solidity uses; getting one wrong would read zero for ever and
// silently allow or block the wrong accounts.
func TestStorageSlotsMatchSolidity(t *testing.T) {
	// Solidity puts mapping[key] at keccak256(abi.encode(key, slot)): the key
	// left-padded to 32 bytes, then the slot index left-padded to 32 bytes.
	// Recomputing it independently here catches a helper that pads the wrong
	// operand or hashes them in the wrong order.
	got := mapSlot(alice, activeNameSlot)
	manual := crypto.Keccak256Hash(
		common.LeftPadBytes(alice.Bytes(), 32),
		common.LeftPadBytes([]byte{activeNameSlot}, 32),
	)
	if got != manual {
		t.Fatalf("mapSlot disagrees with an independent computation: %s vs %s", got, manual)
	}

	// Plain variables sit at the slot index itself, left-padded.
	if valueSlot(gracePeriodSlot) != common.HexToHash("0x03") {
		t.Fatalf("gracePeriod slot = %s, want 0x03", valueSlot(gracePeriodSlot))
	}
	if valueSlot(guardEnabledSlot) != common.HexToHash("0x04") {
		t.Fatalf("guardEnabled slot = %s, want 0x04", valueSlot(guardEnabledSlot))
	}
	if valueSlot(registrarSlot) != common.HexToHash("0x05") {
		t.Fatalf("registrar slot = %s, want 0x05", valueSlot(registrarSlot))
	}

	// Different addresses must land on different keys.
	if mapSlot(alice, exemptSlot) == mapSlot(bob, exemptSlot) {
		t.Fatal("two addresses collided in the exempt mapping")
	}
	// The same address in different mappings must land on different keys.
	if mapSlot(alice, activeNameSlot) == mapSlot(alice, exemptSlot) {
		t.Fatal("activeName and exempt collided for the same address")
	}
}

func TestIsExemptAndGuardActive(t *testing.T) {
	configure(t)
	s := newState()
	if IsExempt(s, alice) {
		t.Fatal("alice is not exempt yet")
	}
	s.setExempt(alice)
	if !IsExempt(s, alice) {
		t.Fatal("alice should be exempt now")
	}
	if !GuardActive(s) {
		t.Fatal("GuardActive should be true for this state")
	}
	s[valueSlot(guardEnabledSlot)] = common.Hash{}
	if GuardActive(s) {
		t.Fatal("GuardActive should be false once the switch is off")
	}
}
