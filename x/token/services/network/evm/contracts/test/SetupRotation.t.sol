// SPDX-License-Identifier: Apache-2.0
pragma solidity 0.8.24;

import {Test} from "forge-std/Test.sol";
import {TokenState} from "../src/TokenState.sol";
import {EndorsementVerifier} from "../src/EndorsementVerifier.sol";
import {StateDelta} from "../src/StateDelta.sol";

/// @title GHSA-prr5-fq6p-qq7x: a Go-endorsed public-parameters rotation applies on-chain
/// @notice Applies the setup delta that three real Go endorsers (2-of-3) signed for a rotation
///         authorized by a current issuer (endorsement/setupauth_gate_test.go pins the fixture). The
///         contract does not check who authorized a rotation: that gate is in the endorsers, which
///         refuse a non-issuer's rotation (same Go test file), so the quorum signature is the only
///         on-chain control. Controls: an altered rotation fails and the rotation applies once.
contract SetupRotationTest is Test {
    string internal fx;
    TokenState internal ts;

    function setUp() public {
        fx = vm.readFile("test/setup_rotation_fixture.json");
        EndorsementVerifier verifier =
            new EndorsementVerifier(vm.parseJsonAddressArray(fx, ".endorsers"), vm.parseJsonUint(fx, ".threshold"));
        // The endorsers signed for this verifyingContract: put the implementation code there.
        address at = vm.parseJsonAddress(fx, ".verifyingContract");
        vm.etch(at, address(new TokenState()).code);
        ts = TokenState(at);
        ts.initialize(address(verifier), address(this), address(0), vm.parseJsonBytes(fx, ".pp0"), false);
    }

    function _delta() internal view returns (StateDelta memory d) {
        d.anchor = vm.parseJsonBytes32(fx, ".delta.anchor");
        d.tokenRequestHash = vm.parseJsonBytes32(fx, ".delta.tokenRequestHash");
        d.publicParamsHash = vm.parseJsonBytes32(fx, ".delta.publicParamsHash");
        d.publicParamsVersion = uint64(vm.parseJsonUint(fx, ".delta.publicParamsVersion"));
        d.isSetup = true;
        d.setupParameters = vm.parseJsonBytes(fx, ".delta.setupParameters");
    }

    function _sigs() internal view returns (bytes[] memory s) {
        s = new bytes[](2);
        s[0] = vm.parseJsonBytes(fx, ".signatures[0]");
        s[1] = vm.parseJsonBytes(fx, ".signatures[1]");
    }

    function test_IssuerAuthorizedRotation_AppliesWithGoSignatures() public {
        StateDelta memory d = _delta();
        assertTrue(ts.applyStateDelta(d, _sigs()));
        assertEq(ts.getPublicParamsVersion(), 1);
        assertEq(ts.getPublicParameters(), d.setupParameters);
    }

    function test_AlteredRotation_Rejected() public {
        StateDelta memory d = _delta();
        d.setupParameters = bytes("attacker-chosen-parameters");
        vm.expectPartialRevert(EndorsementVerifier.UnauthorizedSigner.selector);
        ts.applyStateDelta(d, _sigs());
    }

    function test_Rotation_CannotBeAppliedTwice() public {
        StateDelta memory d = _delta();
        ts.applyStateDelta(d, _sigs());
        vm.expectPartialRevert(TokenState.AnchorAlreadyProcessed.selector);
        ts.applyStateDelta(d, _sigs());
    }
}
