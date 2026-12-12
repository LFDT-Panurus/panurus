// SPDX-License-Identifier: Apache-2.0
pragma solidity 0.8.24;

/// @title AccessControl
/// @notice A minimal role-based access control for the driver's contracts: an account either holds a
///         role or it does not, and every role is administered by DEFAULT_ADMIN_ROLE. Kept in-tree
///         rather than imported so the contracts stay free of third-party Solidity dependencies.
///
/// @dev    Storage lives in the inheriting contract's own slots, so it works unchanged behind an
///         EIP-1167 clone: each clone has its own role table. The roles are seeded by the inheriting
///         contract (in a constructor or initializer) through `_grantRole`.
///
///         An inheriting contract that grants no role to anyone has no administration at all, which is
///         the pre-roles behaviour: nothing role-gated can ever be called and the endorser quorum
///         remains the only authority.
abstract contract AccessControl {
    /// @notice The role that grants and revokes every role, itself included.
    bytes32 public constant DEFAULT_ADMIN_ROLE = 0x00;

    mapping(bytes32 role => mapping(address account => bool)) private _roles;

    error AccessControlUnauthorizedAccount(address account, bytes32 role);
    error AccessControlBadConfirmation();

    event RoleGranted(bytes32 indexed role, address indexed account, address indexed sender);
    event RoleRevoked(bytes32 indexed role, address indexed account, address indexed sender);

    modifier onlyRole(bytes32 role) {
        if (!_roles[role][msg.sender]) revert AccessControlUnauthorizedAccount(msg.sender, role);
        _;
    }

    /// @notice Whether `account` holds `role`.
    function hasRole(bytes32 role, address account) public view returns (bool) {
        return _roles[role][account];
    }

    /// @notice The role that administers `role`. It is DEFAULT_ADMIN_ROLE for every role.
    function getRoleAdmin(bytes32) public pure returns (bytes32) {
        return DEFAULT_ADMIN_ROLE;
    }

    /// @notice Grants `role` to `account`. Only a DEFAULT_ADMIN_ROLE holder may call it.
    function grantRole(bytes32 role, address account) external onlyRole(DEFAULT_ADMIN_ROLE) {
        _grantRole(role, account);
    }

    /// @notice Revokes `role` from `account`. Only a DEFAULT_ADMIN_ROLE holder may call it, and it can
    ///         revoke DEFAULT_ADMIN_ROLE from any holder, itself included.
    function revokeRole(bytes32 role, address account) external onlyRole(DEFAULT_ADMIN_ROLE) {
        _revokeRole(role, account);
    }

    /// @notice Gives up `role` held by the caller, e.g. a key that is about to be retired.
    /// @param  callerConfirmation must equal msg.sender, so a role is never dropped by a mistyped call.
    function renounceRole(bytes32 role, address callerConfirmation) external {
        if (callerConfirmation != msg.sender) revert AccessControlBadConfirmation();
        _revokeRole(role, msg.sender);
    }

    function _grantRole(bytes32 role, address account) internal {
        if (!_roles[role][account]) {
            _roles[role][account] = true;
            emit RoleGranted(role, account, msg.sender);
        }
    }

    function _revokeRole(bytes32 role, address account) internal {
        if (_roles[role][account]) {
            _roles[role][account] = false;
            emit RoleRevoked(role, account, msg.sender);
        }
    }
}
