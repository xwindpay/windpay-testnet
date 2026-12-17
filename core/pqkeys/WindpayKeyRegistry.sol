// SPDX-License-Identifier: LGPL-3.0-only
pragma solidity 0.8.24;

/// @title WindPay Key Registry (system contract at 0x0000000000000000000000000000000000005000)
/// @notice Links an existing account to an ML-DSA key, in two steps:
///
///   1. propose(alg, pubKey) from the account itself (its old ECDSA key).
///      This only records a PENDING key. The account keeps working as before.
///   2. The account sends one ML-DSA (type 5) transaction signed with that key.
///      The node checks the signature, and only then moves the key from
///      pendingOf to keyOf. From that block the account is LOCKED: the node
///      rejects every ECDSA transaction from it, and ecrecover returns nothing
///      for it.
///
/// Step 2 proves the user really holds the new key, so a wrong or mistyped
/// key can never lock an account: it stays pending and is simply never used.
///
/// Changing the key later (rotation) is the same two steps, sent from the
/// locked account with its current ML-DSA key.
///
/// The node reads keyOf (slot 0) and pendingOf (slot 1) directly from storage
/// and is the only writer of keyOf. Do not reorder the two mappings.
contract WindpayKeyRegistry {
    /// Active ML-DSA key fingerprint: keccak256(alg || pubKey). Non-zero = locked.
    mapping(address => bytes32) public keyOf; // slot 0, written only by the node
    /// Proposed key, waiting for its first signed transaction.
    mapping(address => bytes32) public pendingOf; // slot 1

    uint8 public constant ALG_MLDSA44 = 1;
    uint8 public constant ALG_MLDSA65 = 2;

    event KeyProposed(address indexed account, uint8 alg, bytes32 keyHash);
    event KeyProposalCancelled(address indexed account);
    /// Emitted by the node (not by this code) when a pending key becomes active.
    event KeyActivated(address indexed account, bytes32 keyHash);

    function propose(uint8 alg, bytes calldata pubKey) external {
        // Only an account signing for itself. A contract cannot be locked.
        require(msg.sender == tx.origin, "WKR: accounts only");
        require(
            (alg == ALG_MLDSA44 && pubKey.length == 1312) || (alg == ALG_MLDSA65 && pubKey.length == 1952),
            "WKR: wrong algorithm or key size"
        );
        bytes32 h = keccak256(abi.encodePacked(alg, pubKey));
        require(h != keyOf[msg.sender], "WKR: key already active");
        pendingOf[msg.sender] = h;
        emit KeyProposed(msg.sender, alg, h);
    }

    function cancel() external {
        require(msg.sender == tx.origin, "WKR: accounts only");
        require(pendingOf[msg.sender] != bytes32(0), "WKR: nothing pending");
        delete pendingOf[msg.sender];
        emit KeyProposalCancelled(msg.sender);
    }

    function isLocked(address account) external view returns (bool) {
        return keyOf[account] != bytes32(0);
    }
}
