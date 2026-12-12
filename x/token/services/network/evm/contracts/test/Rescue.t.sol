// SPDX-License-Identifier: Apache-2.0
pragma solidity 0.8.24;

import {Test} from "forge-std/Test.sol";
import {TokenState} from "../src/TokenState.sol";
import {TokenStateFactory} from "../src/TokenStateFactory.sol";
import {EndorsementVerifier} from "../src/EndorsementVerifier.sol";
import {AccessControl} from "../src/AccessControl.sol";

/// @dev A minimal ERC-20 whose `transfer` behaviour is selectable, to cover the token shapes found in
///      the wild: standard (returns true), no return value (USDT-style) and returns false.
contract MockERC20 {
    enum Mode {
        Standard,
        NoReturn,
        ReturnsFalse
    }

    mapping(address => uint256) public balanceOf;
    Mode private mode;

    constructor(Mode mode_) {
        mode = mode_;
    }

    function mint(address to, uint256 amount) external {
        balanceOf[to] += amount;
    }

    function transfer(address to, uint256 amount) external returns (bool) {
        if (mode == Mode.ReturnsFalse) return false;
        balanceOf[msg.sender] -= amount;
        balanceOf[to] += amount;
        if (mode == Mode.NoReturn) {
            assembly {
                return(0, 0)
            }
        }
        return true;
    }
}

/// @dev Refuses ETH, to check a failed ETH rescue reverts instead of passing silently.
contract RejectsETH {}

/// @title Rescue tests
/// @notice ERC-20 tokens and ETH that reach a TokenState clone by mistake can be returned by a
///         RESCUER_ROLE holder, and by nobody else.
contract RescueTest is Test {
    TokenState private ts;

    address private constant admin = address(0xAD);
    address private constant owner = address(0x0E);
    address private constant stranger = address(0x5757);

    function setUp() public {
        address[] memory endorsers = new address[](1);
        endorsers[0] = vm.addr(0xA11CE);
        EndorsementVerifier verifier = new EndorsementVerifier(endorsers, 1);
        TokenStateFactory factory = new TokenStateFactory(address(new TokenState()));
        ts = TokenState(factory.create(address(verifier), address(this), admin, "pp-v0", false));
    }

    function _token(MockERC20.Mode mode) internal returns (MockERC20 t) {
        t = new MockERC20(mode);
        t.mint(address(ts), 100); // somebody sent 100 to the clone by mistake
    }

    function test_Initialize_GrantsRescuer() public view {
        assertTrue(ts.hasRole(ts.RESCUER_ROLE(), admin));
    }

    function test_RescueERC20_Standard() public {
        MockERC20 t = _token(MockERC20.Mode.Standard);
        vm.expectEmit(address(ts));
        emit TokenState.Rescued(address(t), owner, 60);
        vm.prank(admin);
        ts.rescueERC20(address(t), owner, 60);
        assertEq(t.balanceOf(owner), 60);
        assertEq(t.balanceOf(address(ts)), 40);
    }

    function test_RescueERC20_NoReturnValue() public {
        MockERC20 t = _token(MockERC20.Mode.NoReturn);
        vm.prank(admin);
        ts.rescueERC20(address(t), owner, 100);
        assertEq(t.balanceOf(owner), 100);
    }

    function test_RescueERC20_ReturnsFalse_Reverts() public {
        MockERC20 t = _token(MockERC20.Mode.ReturnsFalse);
        vm.prank(admin);
        vm.expectRevert(abi.encodeWithSelector(TokenState.RescueFailed.selector, address(t)));
        ts.rescueERC20(address(t), owner, 100);
    }

    function test_RescueERC20_NotAContract_Reverts() public {
        address eoa = address(0xE0A);
        vm.prank(admin);
        vm.expectRevert(abi.encodeWithSelector(TokenState.RescueFailed.selector, eoa));
        ts.rescueERC20(eoa, owner, 1);
    }

    function test_RescueERC20_OverBalance_Reverts() public {
        MockERC20 t = _token(MockERC20.Mode.Standard);
        vm.prank(admin);
        vm.expectRevert(abi.encodeWithSelector(TokenState.RescueFailed.selector, address(t)));
        ts.rescueERC20(address(t), owner, 101);
    }

    function test_RescueERC20_ToZero_Reverts() public {
        MockERC20 t = _token(MockERC20.Mode.Standard);
        vm.prank(admin);
        vm.expectRevert(TokenState.RescueToZeroAddress.selector);
        ts.rescueERC20(address(t), address(0), 1);
    }

    function test_RescueERC20_OnlyRescuer() public {
        MockERC20 t = _token(MockERC20.Mode.Standard);
        bytes32 role = ts.RESCUER_ROLE();
        vm.prank(stranger);
        vm.expectRevert(abi.encodeWithSelector(AccessControl.AccessControlUnauthorizedAccount.selector, stranger, role));
        ts.rescueERC20(address(t), stranger, 100);
    }

    function test_PlainETH_IsRefused() public {
        vm.deal(stranger, 1 ether);
        vm.prank(stranger);
        (bool ok,) = address(ts).call{value: 1 ether}("");
        assertFalse(ok);
    }

    function test_RescueETH_ForcedBalance() public {
        vm.deal(address(ts), 1 ether); // stands in for selfdestruct or a coinbase reward
        vm.expectEmit(address(ts));
        emit TokenState.Rescued(address(0), owner, 0.4 ether);
        vm.prank(admin);
        ts.rescueETH(payable(owner), 0.4 ether);
        assertEq(owner.balance, 0.4 ether);
        assertEq(address(ts).balance, 0.6 ether);
    }

    function test_RescueETH_ToZero_Reverts() public {
        vm.deal(address(ts), 1 ether);
        vm.prank(admin);
        vm.expectRevert(TokenState.RescueToZeroAddress.selector);
        ts.rescueETH(payable(address(0)), 0.1 ether);
    }

    function test_RescueETH_OverBalance_Reverts() public {
        vm.deal(address(ts), 1 ether);
        vm.prank(admin);
        vm.expectRevert(abi.encodeWithSelector(TokenState.RescueFailed.selector, address(0)));
        ts.rescueETH(payable(owner), 2 ether);
    }

    function test_RescueETH_RecipientRefuses_Reverts() public {
        vm.deal(address(ts), 1 ether);
        address refuser = address(new RejectsETH());
        vm.prank(admin);
        vm.expectRevert(abi.encodeWithSelector(TokenState.RescueFailed.selector, address(0)));
        ts.rescueETH(payable(refuser), 1 ether);
    }

    function test_RescueETH_OnlyRescuer() public {
        vm.deal(address(ts), 1 ether);
        bytes32 role = ts.RESCUER_ROLE();
        vm.prank(stranger);
        vm.expectRevert(abi.encodeWithSelector(AccessControl.AccessControlUnauthorizedAccount.selector, stranger, role));
        ts.rescueETH(payable(stranger), 1 ether);
    }

    function test_ZeroAdmin_CannotRescue() public {
        address[] memory endorsers = new address[](1);
        endorsers[0] = vm.addr(0xA11CE);
        EndorsementVerifier verifier = new EndorsementVerifier(endorsers, 1);
        TokenStateFactory factory = new TokenStateFactory(address(new TokenState()));
        TokenState bare = TokenState(factory.create(address(verifier), address(this), address(0), "pp-v0", false));
        assertFalse(bare.hasRole(bare.RESCUER_ROLE(), address(0)));
    }
}
