// SPDX-License-Identifier: Apache-2.0
pragma solidity 0.8.24;

import {EIP712} from "./EIP712.sol";

/// @title EndorsementVerifier
/// @notice Holds the authorized endorser set + threshold and verifies a quorum of EIP-712 endorser
///         signatures over a precomputed digest. This contract performs NO token validation. Under the
///         Approach-2 trust model, correctness is established off-chain by the endorser quorum; the chain
///         only checks that a threshold of authorized, distinct endorsers signed the exact digest.
///
/// @dev    `verify` takes the final EIP-712 `digest`, not a `structHash`. The digest binds the domain
///         separator, which includes `verifyingContract = TokenState`; TokenState is a per-TMS clone,
///         so it (not this verifier) owns the domain and computes the digest. Keeping the verifier a
///         pure digest-checker decouples it from any specific TokenState address and avoids a
///         verifier<->TokenState address chicken-and-egg. See EIP712.digest / TokenState.
///
///         Governance: the deployer seeds the initial endorser set + threshold at construction. After
///         that the set changes only through `updateEndorsers`, signed by a quorum of the current set.
///         That is how a compromised or retired key is rotated out while the rest of the quorum is
///         still honest. There is deliberately no admin path: TokenState accepts whatever this
///         verifier's quorum signs, so whoever can name the endorsers controls all token state, and
///         that power stays with the quorum that already holds it.
///
///         Every TokenState pointing at this verifier sees a rotation from the next block on. Deltas
///         signed by a removed endorser stop verifying, including ones already endorsed and in flight.
contract EndorsementVerifier {
    /// @dev EIP-712 type of a rotation. Signed under this verifier's own domain (verifyingContract is
    ///      this contract, not a TokenState), so neither kind of signature can stand in for the other.
    bytes32 private constant ENDORSER_SET_UPDATE_TYPEHASH =
        keccak256("EndorserSetUpdate(address[] endorsers,uint256 threshold,uint256 nonce)");

    /// @dev secp256k1 group-order / 2. Signatures with `s` above this are malleable (EIP-2) and rejected.
    uint256 private constant SECP256K1_N_HALF = 0x7FFFFFFFFFFFFFFFFFFFFFFFFFFFFFFF5D576E7357A4501DDFE92F46681B20A0;

    /// @dev Length in bytes of a canonical {r (32), s (32), v (1)} signature.
    uint256 private constant SIGNATURE_LENGTH = 65;

    mapping(address => bool) private _isEndorser;
    address[] private _endorsers;
    uint256 private _threshold;
    /// @dev Number of rotations applied; a rotation signs the current value, so each is usable once.
    uint256 private _rotationNonce;

    error InvalidThreshold(uint256 threshold, uint256 endorserCount);
    error ZeroEndorser();
    error DuplicateEndorser(address endorser);
    error InsufficientEndorsements(uint256 provided, uint256 threshold);
    error InvalidSignatureLength(uint256 length);
    error InvalidSignatureV(uint8 v);
    error HighSValue();
    error UnauthorizedSigner(address signer);
    error DuplicateSigner(address signer);

    /// @notice Emitted at construction and on every rotation with the complete new set.
    event EndorserSetUpdated(address[] endorsers, uint256 threshold);

    /// @param endorsers the initial authorized endorser addresses (no zero, no duplicates).
    /// @param threshold minimum number of distinct endorser signatures required; 1 <= threshold <= len.
    constructor(address[] memory endorsers, uint256 threshold) {
        _setEndorsers(endorsers, threshold);
    }

    /// @notice Replaces the endorser set and threshold, under the same rules as the constructor.
    ///         Anyone may submit it; what authorises it is `signatures`, a quorum of the current set over
    ///         `endorserSetUpdateDigest(endorsers, threshold)`, checked exactly as `verify` checks a delta.
    /// @dev    The replacement is whole, not incremental, so the resulting set is exactly what the
    ///         signers approved and the emitted event describes it completely.
    function updateEndorsers(address[] calldata endorsers, uint256 threshold, bytes[] calldata signatures) external {
        _verify(endorserSetUpdateDigest(endorsers, threshold), signatures);
        _rotationNonce += 1;
        for (uint256 i = 0; i < _endorsers.length; i++) {
            _isEndorser[_endorsers[i]] = false;
        }
        delete _endorsers;
        _setEndorsers(endorsers, threshold);
    }

    function _setEndorsers(address[] memory endorsers, uint256 threshold) private {
        if (threshold == 0 || threshold > endorsers.length) {
            revert InvalidThreshold(threshold, endorsers.length);
        }
        for (uint256 i = 0; i < endorsers.length; i++) {
            address e = endorsers[i];
            if (e == address(0)) revert ZeroEndorser();
            if (_isEndorser[e]) revert DuplicateEndorser(e);
            _isEndorser[e] = true;
            _endorsers.push(e);
        }
        _threshold = threshold;
        emit EndorserSetUpdated(endorsers, threshold);
    }

    /// @notice Reverts unless `signatures` contains at least `threshold` signatures AND every provided
    ///         signature is a valid signature over `digest` from a distinct current endorser (strict
    ///         semantics: the contract does not scan for "threshold valid among garbage". The initiator
    ///         curates the bundle, and a partially-invalid one signals a broken or malicious initiator).
    ///         Returns true on success (never false; failures revert with a typed reason so
    ///         callers/receipts get a precise cause).
    /// @param digest the EIP-712 signing digest (computed by TokenState from the typed StateDelta).
    /// @param signatures 65-byte {r,s,v} signatures; low-s and v in {27,28} enforced.
    function verify(bytes32 digest, bytes[] calldata signatures) external view returns (bool) {
        _verify(digest, signatures);
        return true;
    }

    /// @notice The EIP-712 digest the current endorsers sign to approve replacing the set with
    ///         `endorsers` and `threshold`. It binds this verifier, the chain and the current rotation
    ///         nonce, so an approval cannot be replayed after the set has moved on.
    function endorserSetUpdateDigest(address[] calldata endorsers, uint256 threshold) public view returns (bytes32) {
        bytes32 structHash = keccak256(
            abi.encode(ENDORSER_SET_UPDATE_TYPEHASH, keccak256(abi.encodePacked(endorsers)), threshold, _rotationNonce)
        );
        return EIP712.digest(EIP712.domainSeparator(block.chainid, address(this)), structHash);
    }

    /// @notice How many rotations have been applied; the nonce the next rotation must be signed over.
    function getRotationNonce() external view returns (uint256) {
        return _rotationNonce;
    }

    function _verify(bytes32 digest, bytes[] calldata signatures) private view {
        uint256 n = signatures.length;
        if (n < _threshold) revert InsufficientEndorsements(n, _threshold);

        address[] memory seen = new address[](n);
        for (uint256 i = 0; i < n; i++) {
            address signer = _recover(digest, signatures[i]);
            if (!_isEndorser[signer]) revert UnauthorizedSigner(signer);
            for (uint256 j = 0; j < i; j++) {
                // Uniqueness: N signatures from one endorser must not count as N (raised by @arner).
                if (seen[j] == signer) revert DuplicateSigner(signer);
            }
            seen[i] = signer;
        }
    }

    /// @notice Whether `a` is a current authorized endorser.
    function isEndorser(address a) external view returns (bool) {
        return _isEndorser[a];
    }

    /// @notice The current endorser set.
    function getEndorsers() external view returns (address[] memory) {
        return _endorsers;
    }

    /// @notice The current signature threshold.
    function getThreshold() external view returns (uint256) {
        return _threshold;
    }

    /// @dev Recovers the signer of a canonical, non-malleable signature, reverting on any malformation.
    function _recover(bytes32 digest, bytes calldata sig) private pure returns (address) {
        if (sig.length != SIGNATURE_LENGTH) revert InvalidSignatureLength(sig.length);

        bytes32 r;
        bytes32 s;
        uint8 v;
        assembly {
            r := calldataload(sig.offset)
            s := calldataload(add(sig.offset, 32))
            v := byte(0, calldataload(add(sig.offset, 64)))
        }

        if (v != 27 && v != 28) revert InvalidSignatureV(v);
        if (uint256(s) > SECP256K1_N_HALF) revert HighSValue();

        address signer = ecrecover(digest, v, r, s);
        // ecrecover returns address(0) on an invalid signature; it can never be a seeded endorser.
        if (signer == address(0)) revert UnauthorizedSigner(address(0));

        return signer;
    }
}
