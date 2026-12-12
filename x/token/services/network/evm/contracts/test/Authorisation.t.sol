// SPDX-License-Identifier: Apache-2.0
pragma solidity 0.8.24;

import {Test} from "forge-std/Test.sol";
import {TokenState} from "../src/TokenState.sol";
import {TokenStateFactory} from "../src/TokenStateFactory.sol";
import {EndorsementVerifier} from "../src/EndorsementVerifier.sol";
import {AccessControl} from "../src/AccessControl.sol";
import {EIP712} from "../src/EIP712.sol";
import {StateDelta, OutputToken} from "../src/StateDelta.sol";

/// @title Authorisation tests
/// @notice The admin and its roles, the pause on TokenState, and the quorum-signed endorser-set
///         rotation on EndorsementVerifier.
contract AuthorisationTest is Test {
    TokenState private ts;
    EndorsementVerifier private verifier;
    TokenStateFactory private factory;

    uint256 private constant keyA = 0xA11CE;
    uint256 private constant keyB = 0xB0B;
    uint256 private constant keyC = 0xC0C;

    address private constant admin = address(0xAD);
    address private constant stranger = address(0x5757);
    address private constant pauser = address(0x9A05);

    bytes private pp0 = "pp-v0";

    function setUp() public {
        address[] memory endorsers = new address[](2);
        endorsers[0] = vm.addr(keyA);
        endorsers[1] = vm.addr(keyB);
        verifier = new EndorsementVerifier(endorsers, 2);
        factory = new TokenStateFactory(address(new TokenState()));
        ts = TokenState(factory.create(address(verifier), address(this), admin, pp0, false));
    }

    // --- helpers -----------------------------------------------------------------------------------

    function _issue(bytes32 anchor) internal view returns (StateDelta memory d) {
        d.anchor = anchor;
        d.outputs = new OutputToken[](1);
        d.outputs[0] = OutputToken({
            tokenID: keccak256(abi.encode(anchor, uint256(0))),
            snMarker: keccak256(abi.encode(anchor, uint256(0), keccak256("tok"))),
            tokenData: "tok"
        });
        d.tokenRequestHash = keccak256(abi.encodePacked("req", anchor));
        d.publicParamsHash = sha256(pp0);
        d.publicParamsVersion = 0;
    }

    function _sign(StateDelta memory d, uint256 k1, uint256 k2) internal view returns (bytes[] memory sigs) {
        bytes32 digest = EIP712.digest(EIP712.domainSeparator(block.chainid, address(ts)), EIP712.hashStruct(d));
        sigs = new bytes[](2);
        (uint8 v, bytes32 r, bytes32 s) = vm.sign(k1, digest);
        sigs[0] = abi.encodePacked(r, s, v);
        (v, r, s) = vm.sign(k2, digest);
        sigs[1] = abi.encodePacked(r, s, v);
    }

    function _unauthorized(address who, bytes32 role) internal pure returns (bytes memory) {
        return abi.encodeWithSelector(AccessControl.AccessControlUnauthorizedAccount.selector, who, role);
    }

    // --- seeding -----------------------------------------------------------------------------------

    function test_Initialize_GrantsAdminRoles() public view {
        assertTrue(ts.hasRole(ts.DEFAULT_ADMIN_ROLE(), admin));
        assertTrue(ts.hasRole(ts.PAUSER_ROLE(), admin));
        assertFalse(ts.hasRole(ts.DEFAULT_ADMIN_ROLE(), address(this)), "deployer is a record, not an admin");
    }

    function test_ZeroAdmin_LeavesNoRoles() public {
        TokenState bare = TokenState(factory.create(address(verifier), address(this), address(0), pp0, false));
        assertFalse(bare.hasRole(bare.DEFAULT_ADMIN_ROLE(), address(0)));
        assertFalse(bare.hasRole(bare.PAUSER_ROLE(), address(0)));
        bytes32 role = bare.PAUSER_ROLE();
        vm.prank(address(0));
        vm.expectRevert(_unauthorized(address(0), role));
        bare.pause();
    }

    // --- role management ---------------------------------------------------------------------------

    function test_Admin_GrantsAndRevokes() public {
        bytes32 role = ts.PAUSER_ROLE();
        vm.prank(admin);
        ts.grantRole(role, pauser);
        assertTrue(ts.hasRole(role, pauser));

        vm.prank(admin);
        ts.revokeRole(role, pauser);
        assertFalse(ts.hasRole(role, pauser));
    }

    function test_Stranger_CannotGrant() public {
        bytes32 role = ts.PAUSER_ROLE();
        bytes32 adminRole = ts.DEFAULT_ADMIN_ROLE();
        vm.prank(stranger);
        vm.expectRevert(_unauthorized(stranger, adminRole));
        ts.grantRole(role, stranger);
    }

    function test_Renounce_RequiresConfirmation() public {
        bytes32 role = ts.PAUSER_ROLE();
        vm.prank(admin);
        vm.expectRevert(AccessControl.AccessControlBadConfirmation.selector);
        ts.renounceRole(role, stranger);

        vm.prank(admin);
        ts.renounceRole(role, admin);
        assertFalse(ts.hasRole(role, admin));
    }

    // --- pause -------------------------------------------------------------------------------------

    function test_Pause_BlocksApplyStateDelta() public {
        StateDelta memory d = _issue(keccak256("a1"));
        bytes[] memory sigs = _sign(d, keyA, keyB);

        vm.prank(admin);
        ts.pause();
        assertTrue(ts.paused());

        vm.expectRevert(TokenState.EnforcedPause.selector);
        ts.applyStateDelta(d, sigs);

        // The same endorsed delta goes through once the contract is unpaused.
        vm.prank(admin);
        ts.unpause();
        assertTrue(ts.applyStateDelta(d, sigs));
    }

    function test_Pause_OnlyPauser() public {
        bytes32 role = ts.PAUSER_ROLE();
        vm.prank(stranger);
        vm.expectRevert(_unauthorized(stranger, role));
        ts.pause();

        vm.prank(admin);
        ts.grantRole(role, pauser);
        vm.prank(pauser);
        ts.pause();
        assertTrue(ts.paused());
    }

    function test_Pause_Twice_Reverts() public {
        vm.startPrank(admin);
        vm.expectRevert(TokenState.ExpectedPause.selector);
        ts.unpause();
        ts.pause();
        vm.expectRevert(TokenState.EnforcedPause.selector);
        ts.pause();
        vm.stopPrank();
    }

    // --- endorser rotation -------------------------------------------------------------------------

    function _approve(address[] memory next, uint256 threshold, uint256 k1, uint256 k2)
        internal
        view
        returns (bytes[] memory sigs)
    {
        bytes32 digest = verifier.endorserSetUpdateDigest(next, threshold);
        sigs = new bytes[](2);
        (uint8 v, bytes32 r, bytes32 s) = vm.sign(k1, digest);
        sigs[0] = abi.encodePacked(r, s, v);
        (v, r, s) = vm.sign(k2, digest);
        sigs[1] = abi.encodePacked(r, s, v);
    }

    function _setAC() internal pure returns (address[] memory next) {
        next = new address[](2);
        next[0] = vm.addr(keyA);
        next[1] = vm.addr(keyC);
    }

    function test_Rotation_QuorumRetiresAnEndorser() public {
        // B's key is retired: A and B approve replacing it with C. Anyone may submit the approval.
        address[] memory next = _setAC();
        bytes[] memory sigs = _approve(next, 2, keyA, keyB);
        vm.expectEmit(address(verifier));
        emit EndorsementVerifier.EndorserSetUpdated(next, 2);
        vm.prank(stranger);
        verifier.updateEndorsers(next, 2, sigs);

        assertFalse(verifier.isEndorser(vm.addr(keyB)));
        assertTrue(verifier.isEndorser(vm.addr(keyC)));
        assertEq(verifier.getEndorsers().length, 2);
        assertEq(verifier.getRotationNonce(), 1);

        StateDelta memory d = _issue(keccak256("a2"));
        vm.expectRevert(abi.encodeWithSelector(EndorsementVerifier.UnauthorizedSigner.selector, vm.addr(keyB)));
        ts.applyStateDelta(d, _sign(d, keyA, keyB));
        assertTrue(ts.applyStateDelta(d, _sign(d, keyA, keyC)));
    }

    /// @dev The review finding this design answers: no single key, admin included, can name itself
    ///      the endorser set and so take over token state.
    function test_Rotation_AdminAloneCannotTakeOver() public {
        address[] memory mine = new address[](1);
        mine[0] = admin;
        vm.prank(admin);
        vm.expectRevert(abi.encodeWithSelector(EndorsementVerifier.InsufficientEndorsements.selector, 0, 2));
        verifier.updateEndorsers(mine, 1, new bytes[](0));
    }

    function test_Rotation_BelowQuorum_Reverts() public {
        address[] memory next = _setAC();
        bytes[] memory one = new bytes[](1);
        one[0] = _approve(next, 2, keyA, keyB)[0];
        vm.expectRevert(abi.encodeWithSelector(EndorsementVerifier.InsufficientEndorsements.selector, 1, 2));
        verifier.updateEndorsers(next, 2, one);
    }

    function test_Rotation_SignedByOutsider_Reverts() public {
        address[] memory next = _setAC();
        bytes[] memory sigs = _approve(next, 2, keyA, keyC); // C is not an endorser yet
        vm.expectRevert(abi.encodeWithSelector(EndorsementVerifier.UnauthorizedSigner.selector, vm.addr(keyC)));
        verifier.updateEndorsers(next, 2, sigs);
    }

    function test_Rotation_TamperedSet_Reverts() public {
        address[] memory next = _setAC();
        bytes[] memory sigs = _approve(next, 2, keyA, keyB);
        next[1] = stranger; // not what A and B approved
        vm.expectPartialRevert(EndorsementVerifier.UnauthorizedSigner.selector);
        verifier.updateEndorsers(next, 2, sigs);
    }

    function test_Rotation_ApprovalCannotBeReplayed() public {
        address[] memory next = _setAC();
        bytes[] memory sigs = _approve(next, 2, keyA, keyB);
        verifier.updateEndorsers(next, 2, sigs);
        // Same approval again: the nonce moved on, and B is no longer an endorser anyway.
        vm.expectPartialRevert(EndorsementVerifier.UnauthorizedSigner.selector);
        verifier.updateEndorsers(next, 2, sigs);
    }

    function test_Rotation_DeltaSignatureIsNotAnApproval() public {
        // A quorum signature over a StateDelta digest must not authorise a rotation.
        address[] memory next = _setAC();
        StateDelta memory d = _issue(keccak256("a3"));
        vm.expectPartialRevert(EndorsementVerifier.UnauthorizedSigner.selector);
        verifier.updateEndorsers(next, 2, _sign(d, keyA, keyB));
    }

    function test_Rotation_ValidatesLikeConstructor() public {
        address[] memory dup = new address[](2);
        dup[0] = vm.addr(keyA);
        dup[1] = vm.addr(keyA);
        bytes[] memory sigs = _approve(dup, 1, keyA, keyB);
        vm.expectRevert(abi.encodeWithSelector(EndorsementVerifier.DuplicateEndorser.selector, vm.addr(keyA)));
        verifier.updateEndorsers(dup, 1, sigs);
        // Nothing changed.
        assertTrue(verifier.isEndorser(vm.addr(keyB)));
        assertEq(verifier.getThreshold(), 2);
        assertEq(verifier.getRotationNonce(), 0);
    }

    /// @dev Cross-check `endorserSetUpdateDigest` against an independent EIP-712 vector (computed
    ///      with `cast wallet sign --data` over domain Panurus/1, chainId 31337, nonce 0) so the
    ///      rotation tests do not rely solely on the contract's own digest helper.
    function test_Rotation_DigestMatchesEIP712Vector() public {
        address target = address(0x1111111111111111111111111111111111111111);
        vm.etch(target, address(verifier).code);
        vm.chainId(31337);

        address[] memory next = new address[](2);
        next[0] = address(0x1000000000000000000000000000000000000001);
        next[1] = address(0x2000000000000000000000000000000000000002);

        assertEq(
            EndorsementVerifier(target).endorserSetUpdateDigest(next, 2),
            0xda78aaf5b4bd62350038d6ef38f709a3e9397b3cdfe41fc20afcb3f2db641b0a
        );
    }
}
