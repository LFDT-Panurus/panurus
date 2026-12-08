-- Rows that a node of v0.29.0 stores for the TMS [n, c, ns] under the table prefix "legacy".
-- Values are portable between SQLite and Postgres: ASCII literals for the bytea columns.

-- Owner side: one pending transaction, and one confirmed that created a token of alice.
INSERT INTO legacy_n__c__ns_requests (tx_id, request, status, status_message, application_metadata, public_metadata, pp_hash, stored_at)
VALUES ('tx1', 'request1', 1, '', '{}', '{}', 'pphash', '2026-01-02 03:04:05');
INSERT INTO legacy_n__c__ns_requests (tx_id, request, status, status_message, application_metadata, public_metadata, pp_hash, stored_at)
VALUES ('tx2', 'request2', 2, 'ok', '{}', '{}', 'pphash', '2026-01-02 03:04:06');
INSERT INTO legacy_n__c__ns_txs (id, tx_id, action_type, sender_eid, recipient_eid, token_type, amount, stored_at)
VALUES ('00000000-0000-0000-0000-000000000001', 'tx2', 1, 'issuer', 'alice', 'USD', 100, '2026-01-02 03:04:06');
INSERT INTO legacy_n__c__ns_movements (id, tx_id, enrollment_id, token_type, amount, stored_at)
VALUES ('00000000-0000-0000-0000-000000000002', 'tx2', 'alice', 'USD', 100, '2026-01-02 03:04:06');

INSERT INTO legacy_n__c__ns_tokens (tx_id, idx, amount, token_type, quantity, issuer_raw, owner_raw, owner_type, owner_identity, owner_wallet_id, ledger, ledger_type, ledger_metadata, stored_at, owner)
VALUES ('tx2', 0, 100, 'USD', '0x64', 'issuer', 'owner', 'idemix', 'oidentity', 'alice', 'ledger', '1', 'ledgermeta', '2026-01-02 03:04:06', true);
INSERT INTO legacy_n__c__ns_tkn_own (tx_id, idx, wallet_id, spent) VALUES ('tx2', 0, 'alice', false);
-- A token that was spent before the release added ownership.spent, or that the release did not mark: its
-- ownership row says it is unspent, and only tokens.is_deleted says otherwise.
INSERT INTO legacy_n__c__ns_requests (tx_id, request, status, status_message, application_metadata, public_metadata, pp_hash, stored_at)
VALUES ('tx0', 'request0', 2, 'ok', '{}', '{}', 'pphash', '2026-01-02 03:03:00');
INSERT INTO legacy_n__c__ns_tokens (tx_id, idx, amount, token_type, quantity, issuer_raw, owner_raw, owner_type, owner_identity, owner_wallet_id, ledger, ledger_type, ledger_metadata, stored_at, is_deleted, spent_by, spent_at, owner)
VALUES ('tx0', 0, 50, 'USD', '0x32', 'issuer', 'owner', 'idemix', 'oidentity', 'alice', 'ledger', '1', 'ledgermeta', '2026-01-02 03:03:00', true, 'tx2', '2026-01-02 03:04:06', true);
INSERT INTO legacy_n__c__ns_tkn_own (tx_id, idx, wallet_id, spent) VALUES ('tx0', 0, 'alice', false);
INSERT INTO legacy_n__c__ns_public_params (raw_hash, raw, stored_at) VALUES ('pphash', 'publicparams', '2026-01-02 03:04:00');
INSERT INTO legacy_n__c__ns_tkn_locks (tx_id, idx, consumer_tx_id, created_at) VALUES ('tx2', 0, 'tx3', '2026-01-02 03:04:09');

-- Auditor side: its own tables.
INSERT INTO legacy_n__c__ns__aud_requests (tx_id, request, status, status_message, application_metadata, public_metadata, pp_hash, stored_at)
VALUES ('atx1', 'arequest1', 2, 'ok', '{}', '{}', 'pphash', '2026-01-02 03:04:07');

-- Identities and wallets.
INSERT INTO legacy_n__c__ns_id_cfgs (id, type, url, conf, raw, conf_id) VALUES ('alice', 'idemix', 'file:alice', 'conf', 'raw', 'confid1');
INSERT INTO legacy_n__c__ns_wallets (identity_hash, wallet_id, meta, role_id, enrollment_id, created_at, conf_id)
VALUES ('identityhash1', 'alice', 'meta', 1, 'alice', '2026-01-02 03:04:05', 'confid1');
INSERT INTO legacy_n__c__ns_id_signers (identity_hash, identity, info) VALUES ('identityhash1', 'identity', 'info');
INSERT INTO legacy_n__c__ns_id_info (identity_hash, identity, identity_audit_info) VALUES ('identityhash1', 'identity', 'auditinfo');

-- The key store.
INSERT INTO legacy_n__c__ns_key_store (key, val) VALUES ('k1', '"v1"');

-- The endorser: one approved request.
INSERT INTO legacy_n__c__ns_req_vals (tx_id, request, metadata, pp_hash, rejected, reason, status, status_message, stored_at)
VALUES ('etx1', 'erequest', 'null', 'pphash', false, '', 1, '', '2026-01-02 03:04:08');
