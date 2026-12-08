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
/// @notice The controls that sit outside the endorser quorum: the admin and its roles, the pause on
///         TokenState, and the endorser-set rotation on EndorsementVerifier.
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
        verifier = new EndorsementVerifier(endorsers, 2, admin);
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
        assertTrue(verifier.hasRole(verifier.DEFAULT_ADMIN_ROLE(), admin));
        assertTrue(verifier.hasRole(verifier.ENDORSER_ADMIN_ROLE(), admin));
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

    function test_Rotation_RetiresAnEndorser() public {
        // B's key is compromised: replace it with C.
        address[] memory next = new address[](2);
        next[0] = vm.addr(keyA);
        next[1] = vm.addr(keyC);
        vm.expectEmit(address(verifier));
        emit EndorsementVerifier.EndorserSetUpdated(next, 2);
        vm.prank(admin);
        verifier.setEndorsers(next, 2);

        assertFalse(verifier.isEndorser(vm.addr(keyB)));
        assertTrue(verifier.isEndorser(vm.addr(keyC)));
        assertEq(verifier.getEndorsers().length, 2);

        StateDelta memory d = _issue(keccak256("a2"));
        vm.expectRevert(abi.encodeWithSelector(EndorsementVerifier.UnauthorizedSigner.selector, vm.addr(keyB)));
        ts.applyStateDelta(d, _sign(d, keyA, keyB));
        assertTrue(ts.applyStateDelta(d, _sign(d, keyA, keyC)));
    }

    function test_Rotation_ValidatesLikeConstructor() public {
        address[] memory dup = new address[](2);
        dup[0] = vm.addr(keyA);
        dup[1] = vm.addr(keyA);
        vm.startPrank(admin);
        vm.expectRevert(abi.encodeWithSelector(EndorsementVerifier.DuplicateEndorser.selector, vm.addr(keyA)));
        verifier.setEndorsers(dup, 1);
        vm.expectRevert(abi.encodeWithSelector(EndorsementVerifier.InvalidThreshold.selector, 3, 2));
        verifier.setEndorsers(dup, 3);
        vm.stopPrank();
        // Nothing changed.
        assertTrue(verifier.isEndorser(vm.addr(keyB)));
        assertEq(verifier.getThreshold(), 2);
    }

    function test_Rotation_OnlyEndorserAdmin() public {
        address[] memory next = new address[](1);
        next[0] = stranger;
        bytes32 role = verifier.ENDORSER_ADMIN_ROLE();
        vm.prank(stranger);
        vm.expectRevert(_unauthorized(stranger, role));
        verifier.setEndorsers(next, 1);
    }

    function test_Rotation_ImmutableWithoutAdmin() public {
        address[] memory es = new address[](1);
        es[0] = vm.addr(keyA);
        EndorsementVerifier fixedSet = new EndorsementVerifier(es, 1, address(0));
        bytes32 role = fixedSet.ENDORSER_ADMIN_ROLE();
        vm.prank(address(0));
        vm.expectRevert(_unauthorized(address(0), role));
        fixedSet.setEndorsers(es, 1);
    }
}
