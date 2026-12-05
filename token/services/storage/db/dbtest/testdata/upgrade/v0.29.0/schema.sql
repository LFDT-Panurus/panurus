
		-- Requests
		CREATE TABLE IF NOT EXISTS legacy_n__c__ns_requests (
			tx_id TEXT NOT NULL PRIMARY KEY,
			request BYTEA NOT NULL,
			status INT NOT NULL,
			status_message TEXT NOT NULL,
			application_metadata JSONB NOT NULL,
			public_metadata JSONB NOT NULL,
			pp_hash BYTEA NOT NULL,
			recovery_claimed_by TEXT,
			recovery_claim_expires_at TIMESTAMP,
			stored_at TIMESTAMP NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_status_legacy_n__c__ns_requests ON legacy_n__c__ns_requests ( status );
		CREATE INDEX IF NOT EXISTS idx_recovery_claim_legacy_n__c__ns_requests ON legacy_n__c__ns_requests ( status, recovery_claim_expires_at, stored_at ) WHERE status = 1;
		CREATE INDEX IF NOT EXISTS idx_recovery_expiry_legacy_n__c__ns_requests ON legacy_n__c__ns_requests ( recovery_claim_expires_at ) WHERE recovery_claim_expires_at IS NOT NULL;

		-- Tokens
		CREATE TABLE IF NOT EXISTS legacy_n__c__ns_tokens (
			tx_id TEXT NOT NULL,
			idx INT NOT NULL,
			amount NUMERIC(78, 0) NOT NULL,
			token_type TEXT NOT NULL,
			quantity TEXT NOT NULL,
			issuer_raw BYTEA,
			owner_raw BYTEA NOT NULL,
			owner_type TEXT NOT NULL,
			owner_identity BYTEA NOT NULL,
			owner_wallet_id TEXT,
			ledger BYTEA NOT NULL,
		          ledger_type TEXT DEFAULT '',
			ledger_metadata BYTEA NOT NULL,
			stored_at TIMESTAMP NOT NULL,
			is_deleted BOOL NOT NULL DEFAULT false,
			spent_by TEXT NOT NULL DEFAULT '',
			spent_at TIMESTAMP,
			owner BOOL NOT NULL DEFAULT false,
			auditor BOOL NOT NULL DEFAULT false,
			issuer BOOL NOT NULL DEFAULT false,
			redeemed BOOL NOT NULL DEFAULT false,
			spendable BOOL NOT NULL DEFAULT true,
			PRIMARY KEY (tx_id, idx)
		);
		CREATE INDEX IF NOT EXISTS idx_spent_legacy_n__c__ns_tokens ON legacy_n__c__ns_tokens ( is_deleted, owner );
		CREATE INDEX IF NOT EXISTS idx_ski_cleanup_legacy_n__c__ns_tokens ON legacy_n__c__ns_tokens ( is_deleted, spent_at );
		CREATE INDEX IF NOT EXISTS idx_owner_wallet_id_legacy_n__c__ns_tokens ON legacy_n__c__ns_tokens ( owner_wallet_id );
		CREATE INDEX IF NOT EXISTS idx_owner_wallet_part_legacy_n__c__ns_tokens ON legacy_n__c__ns_tokens ( owner_wallet_id, token_type ) WHERE is_deleted = false AND owner = true;
		-- Covers buildSpendableTokensIteratorByQuery (#2395 phase 4b) end to end: its
		-- equality predicates form the leading columns and its ORDER BY amount is the
		-- trailing one, so the selector's spendable-tokens scan reads rows already in
		-- amount order instead of sorting the whole wallet. Separate from
		-- idx_owner_wallet_part rather than an extra column on it, because that index
		-- already exists in deployed schemas and CREATE INDEX IF NOT EXISTS would not
		-- replace it under the same name.
		CREATE INDEX IF NOT EXISTS idx_spendable_amount_legacy_n__c__ns_tokens ON legacy_n__c__ns_tokens ( owner_wallet_id, token_type, amount ) WHERE is_deleted = false AND owner = true AND spendable = true;
		CREATE INDEX IF NOT EXISTS idx_issued_legacy_n__c__ns_tokens ON legacy_n__c__ns_tokens ( redeemed, token_type ) WHERE issuer = true;

		-- Ownership
		CREATE TABLE IF NOT EXISTS legacy_n__c__ns_tkn_own (
			tx_id TEXT NOT NULL,
			idx INT NOT NULL,
			wallet_id TEXT NOT NULL,
			spent BOOLEAN NOT NULL DEFAULT false,
			PRIMARY KEY (tx_id, idx, wallet_id),
			FOREIGN KEY (tx_id, idx) REFERENCES legacy_n__c__ns_tokens
		);
		CREATE INDEX IF NOT EXISTS idx_wallet_id_legacy_n__c__ns_tkn_own ON legacy_n__c__ns_tkn_own ( wallet_id );
		CREATE INDEX IF NOT EXISTS idx_wallet_unspent_legacy_n__c__ns_tkn_own ON legacy_n__c__ns_tkn_own ( wallet_id ) WHERE spent = false;

		-- Public Parameters
		CREATE TABLE IF NOT EXISTS legacy_n__c__ns_public_params (
			raw_hash BYTEA PRIMARY KEY,
			raw BYTEA NOT NULL,
			stored_at TIMESTAMP NOT NULL 
		);
		CREATE INDEX IF NOT EXISTS stored_at_legacy_n__c__ns_public_params ON legacy_n__c__ns_public_params ( stored_at );

		-- Certifications
		CREATE TABLE IF NOT EXISTS legacy_n__c__ns_tkn_crts (
			tx_id TEXT NOT NULL,
			idx INT NOT NULL,
			certification BYTEA NOT NULL,
			stored_at TIMESTAMP NOT NULL,
			PRIMARY KEY (tx_id, idx),
			FOREIGN KEY (tx_id, idx) REFERENCES legacy_n__c__ns_tokens
		);

		-- Token SKI Cleanups
		CREATE TABLE IF NOT EXISTS legacy_n__c__ns_tkn_ski_cleanups (
			tx_id TEXT NOT NULL,
			idx INT NOT NULL,
			cleaned_at TIMESTAMP NOT NULL,
			cleaned_by TEXT NOT NULL,
			PRIMARY KEY (tx_id, idx),
			FOREIGN KEY (tx_id, idx) REFERENCES legacy_n__c__ns_tokens
		);
		CREATE INDEX IF NOT EXISTS idx_cleaned_at_legacy_n__c__ns_tkn_ski_cleanups ON legacy_n__c__ns_tkn_ski_cleanups ( cleaned_at );
		
		-- TokenLocks
		CREATE TABLE IF NOT EXISTS legacy_n__c__ns_tkn_locks (
			tx_id TEXT NOT NULL,
			idx INT NOT NULL,
			consumer_tx_id TEXT NOT NULL,
			created_at TIMESTAMPTZ NOT NULL,
			PRIMARY KEY(tx_id, idx),
			FOREIGN KEY (tx_id, idx) REFERENCES legacy_n__c__ns_tokens
		);
		CREATE INDEX IF NOT EXISTS idx_consumer_tx_id_legacy_n__c__ns_tkn_locks ON legacy_n__c__ns_tkn_locks ( consumer_tx_id );;

		-- TokenLocks
		CREATE TABLE IF NOT EXISTS legacy_n__c__ns_tkn_locks (
			tx_id TEXT NOT NULL,
			idx INT NOT NULL,
			consumer_tx_id TEXT NOT NULL,
			created_at TIMESTAMPTZ NOT NULL,
			PRIMARY KEY(tx_id, idx),
			FOREIGN KEY (tx_id, idx) REFERENCES legacy_n__c__ns_tokens
		);
		CREATE INDEX IF NOT EXISTS idx_consumer_tx_id_legacy_n__c__ns_tkn_locks ON legacy_n__c__ns_tkn_locks ( consumer_tx_id );;

		-- requests
		CREATE TABLE IF NOT EXISTS legacy_n__c__ns_requests (
			tx_id TEXT NOT NULL PRIMARY KEY,
			request BYTEA NOT NULL,
			status INT NOT NULL,
			status_message TEXT NOT NULL,
			application_metadata JSONB NOT NULL,
			public_metadata JSONB NOT NULL,
			pp_hash BYTEA NOT NULL,
			recovery_claimed_by TEXT,
			recovery_claim_expires_at TIMESTAMP,
			stored_at TIMESTAMP NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_status_legacy_n__c__ns_requests ON legacy_n__c__ns_requests ( status );
		CREATE INDEX IF NOT EXISTS idx_recovery_claim_legacy_n__c__ns_requests ON legacy_n__c__ns_requests ( status, recovery_claim_expires_at, stored_at ) WHERE status = 1;
		CREATE INDEX IF NOT EXISTS idx_recovery_expiry_legacy_n__c__ns_requests ON legacy_n__c__ns_requests ( recovery_claim_expires_at ) WHERE recovery_claim_expires_at IS NOT NULL;

		-- transactions
		CREATE TABLE IF NOT EXISTS legacy_n__c__ns_txs (
			id CHAR(36) NOT NULL PRIMARY KEY,
			tx_id TEXT NOT NULL REFERENCES legacy_n__c__ns_requests,
			action_type INT NOT NULL,
			sender_eid TEXT NOT NULL,
			recipient_eid TEXT NOT NULL,
			token_type TEXT NOT NULL,
			amount NUMERIC(78, 0) NOT NULL,
			stored_at TIMESTAMP NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_tx_id_legacy_n__c__ns_txs ON legacy_n__c__ns_txs ( tx_id );
		CREATE INDEX IF NOT EXISTS idx_storedat_legacy_n__c__ns_txs ON legacy_n__c__ns_txs ( stored_at DESC );
		CREATE INDEX IF NOT EXISTS idx_sender_eid_storedat_legacy_n__c__ns_txs ON legacy_n__c__ns_txs ( sender_eid, stored_at DESC );
		CREATE INDEX IF NOT EXISTS idx_recipient_eid_storedat_legacy_n__c__ns_txs ON legacy_n__c__ns_txs ( recipient_eid, stored_at DESC );

		-- movements
		CREATE TABLE IF NOT EXISTS legacy_n__c__ns_movements (
			id CHAR(36) NOT NULL PRIMARY KEY,
			tx_id TEXT NOT NULL REFERENCES legacy_n__c__ns_requests,
			enrollment_id TEXT NOT NULL,
			token_type TEXT NOT NULL,
			amount NUMERIC(78, 0) NOT NULL,
			stored_at TIMESTAMP NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_tx_id_legacy_n__c__ns_movements ON legacy_n__c__ns_movements ( tx_id );
		CREATE INDEX IF NOT EXISTS idx_eid_storedat_legacy_n__c__ns_movements ON legacy_n__c__ns_movements ( enrollment_id, stored_at );

		-- tea
		CREATE TABLE IF NOT EXISTS legacy_n__c__ns_tx_ends (
			id CHAR(36) NOT NULL PRIMARY KEY,
			tx_id TEXT NOT NULL,
			endorser BYTEA NOT NULL,
            sigma BYTEA NOT NULL,
			stored_at TIMESTAMP NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_tx_id_legacy_n__c__ns_tx_ends ON legacy_n__c__ns_tx_ends ( tx_id );
		
		-- findings
		CREATE TABLE IF NOT EXISTS legacy_n__c__ns_chk_findings (
			finding_key TEXT NOT NULL PRIMARY KEY,
			checker TEXT NOT NULL,
			code TEXT NOT NULL,
			severity INT NOT NULL,
			tx_id TEXT NOT NULL,
			token_id TEXT NOT NULL,
			message TEXT NOT NULL,
			first_seen TIMESTAMP NOT NULL,
			last_seen TIMESTAMP NOT NULL,
			occurrences BIGINT NOT NULL,
			resolved_at TIMESTAMP
		);
		CREATE INDEX IF NOT EXISTS idx_findings_open_legacy_n__c__ns_chk_findings ON legacy_n__c__ns_chk_findings ( checker, last_seen ) WHERE resolved_at IS NULL;
		CREATE INDEX IF NOT EXISTS idx_findings_severity_legacy_n__c__ns_chk_findings ON legacy_n__c__ns_chk_findings ( severity DESC, last_seen DESC );
		CREATE INDEX IF NOT EXISTS idx_findings_tx_id_legacy_n__c__ns_chk_findings ON legacy_n__c__ns_chk_findings ( tx_id );
		;

		-- requests
		CREATE TABLE IF NOT EXISTS legacy_n__c__ns__aud_requests (
			tx_id TEXT NOT NULL PRIMARY KEY,
			request BYTEA NOT NULL,
			status INT NOT NULL,
			status_message TEXT NOT NULL,
			application_metadata JSONB NOT NULL,
			public_metadata JSONB NOT NULL,
			pp_hash BYTEA NOT NULL,
			recovery_claimed_by TEXT,
			recovery_claim_expires_at TIMESTAMP,
			stored_at TIMESTAMP NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_status_legacy_n__c__ns__aud_requests ON legacy_n__c__ns__aud_requests ( status );
		CREATE INDEX IF NOT EXISTS idx_recovery_claim_legacy_n__c__ns__aud_requests ON legacy_n__c__ns__aud_requests ( status, recovery_claim_expires_at, stored_at ) WHERE status = 1;
		CREATE INDEX IF NOT EXISTS idx_recovery_expiry_legacy_n__c__ns__aud_requests ON legacy_n__c__ns__aud_requests ( recovery_claim_expires_at ) WHERE recovery_claim_expires_at IS NOT NULL;

		-- transactions
		CREATE TABLE IF NOT EXISTS legacy_n__c__ns__aud_txs (
			id CHAR(36) NOT NULL PRIMARY KEY,
			tx_id TEXT NOT NULL REFERENCES legacy_n__c__ns__aud_requests,
			action_type INT NOT NULL,
			sender_eid TEXT NOT NULL,
			recipient_eid TEXT NOT NULL,
			token_type TEXT NOT NULL,
			amount NUMERIC(78, 0) NOT NULL,
			stored_at TIMESTAMP NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_tx_id_legacy_n__c__ns__aud_txs ON legacy_n__c__ns__aud_txs ( tx_id );
		CREATE INDEX IF NOT EXISTS idx_storedat_legacy_n__c__ns__aud_txs ON legacy_n__c__ns__aud_txs ( stored_at DESC );
		CREATE INDEX IF NOT EXISTS idx_sender_eid_storedat_legacy_n__c__ns__aud_txs ON legacy_n__c__ns__aud_txs ( sender_eid, stored_at DESC );
		CREATE INDEX IF NOT EXISTS idx_recipient_eid_storedat_legacy_n__c__ns__aud_txs ON legacy_n__c__ns__aud_txs ( recipient_eid, stored_at DESC );

		-- movements
		CREATE TABLE IF NOT EXISTS legacy_n__c__ns__aud_movements (
			id CHAR(36) NOT NULL PRIMARY KEY,
			tx_id TEXT NOT NULL REFERENCES legacy_n__c__ns__aud_requests,
			enrollment_id TEXT NOT NULL,
			token_type TEXT NOT NULL,
			amount NUMERIC(78, 0) NOT NULL,
			stored_at TIMESTAMP NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_tx_id_legacy_n__c__ns__aud_movements ON legacy_n__c__ns__aud_movements ( tx_id );
		CREATE INDEX IF NOT EXISTS idx_eid_storedat_legacy_n__c__ns__aud_movements ON legacy_n__c__ns__aud_movements ( enrollment_id, stored_at );

		-- tea
		CREATE TABLE IF NOT EXISTS legacy_n__c__ns__aud_tx_ends (
			id CHAR(36) NOT NULL PRIMARY KEY,
			tx_id TEXT NOT NULL,
			endorser BYTEA NOT NULL,
            sigma BYTEA NOT NULL,
			stored_at TIMESTAMP NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_tx_id_legacy_n__c__ns__aud_tx_ends ON legacy_n__c__ns__aud_tx_ends ( tx_id );
		
		-- findings
		CREATE TABLE IF NOT EXISTS legacy_n__c__ns__aud_chk_findings (
			finding_key TEXT NOT NULL PRIMARY KEY,
			checker TEXT NOT NULL,
			code TEXT NOT NULL,
			severity INT NOT NULL,
			tx_id TEXT NOT NULL,
			token_id TEXT NOT NULL,
			message TEXT NOT NULL,
			first_seen TIMESTAMP NOT NULL,
			last_seen TIMESTAMP NOT NULL,
			occurrences BIGINT NOT NULL,
			resolved_at TIMESTAMP
		);
		CREATE INDEX IF NOT EXISTS idx_findings_open_legacy_n__c__ns__aud_chk_findings ON legacy_n__c__ns__aud_chk_findings ( checker, last_seen ) WHERE resolved_at IS NULL;
		CREATE INDEX IF NOT EXISTS idx_findings_severity_legacy_n__c__ns__aud_chk_findings ON legacy_n__c__ns__aud_chk_findings ( severity DESC, last_seen DESC );
		CREATE INDEX IF NOT EXISTS idx_findings_tx_id_legacy_n__c__ns__aud_chk_findings ON legacy_n__c__ns__aud_chk_findings ( tx_id );
		;

		-- IdentityConfigurations
		CREATE TABLE IF NOT EXISTS legacy_n__c__ns_id_cfgs (
			id TEXT NOT NULL,
            type TEXT NOT NULL,
			url TEXT NOT NULL,
			conf BYTEA,
			raw BYTEA,
			conf_id TEXT NOT NULL,
			PRIMARY KEY(id, type, url),
			UNIQUE(conf_id)
		);
		CREATE INDEX IF NOT EXISTS idx_ic_type_legacy_n__c__ns_id_cfgs ON legacy_n__c__ns_id_cfgs ( type );

		-- IdentityInfo
		CREATE TABLE IF NOT EXISTS legacy_n__c__ns_id_info (
            identity_hash TEXT NOT NULL PRIMARY KEY,
			identity BYTEA NOT NULL,
			identity_audit_info BYTEA NOT NULL,
			token_metadata BYTEA,
			token_metadata_audit_info BYTEA
		);

		-- Signers
		CREATE TABLE IF NOT EXISTS legacy_n__c__ns_id_signers (
            identity_hash TEXT NOT NULL PRIMARY KEY,
			identity BYTEA NOT NULL,
			info BYTEA
		);
		;

		-- Wallets
		CREATE TABLE IF NOT EXISTS legacy_n__c__ns_wallets (
			identity_hash TEXT NOT NULL,
			wallet_id TEXT NOT NULL,
			meta BYTEA,
            role_id INT NOT NULL,
			enrollment_id TEXT NOT NULL,
			created_at TIMESTAMP,
			conf_id TEXT NOT NULL,
			PRIMARY KEY(identity_hash, wallet_id, role_id),
			FOREIGN KEY(conf_id) REFERENCES legacy_n__c__ns_id_cfgs(conf_id)
		);
		CREATE INDEX IF NOT EXISTS idx_identity_hash_and_rolelegacy_n__c__ns_wallets ON legacy_n__c__ns_wallets ( identity_hash, role_id );
		CREATE INDEX IF NOT EXISTS idx_role_id_legacy_n__c__ns_wallets ON legacy_n__c__ns_wallets ( role_id );
		CREATE INDEX IF NOT EXISTS idx_conf_id_legacy_n__c__ns_wallets ON legacy_n__c__ns_wallets ( conf_id )
		;

		CREATE TABLE IF NOT EXISTS legacy_n__c__ns_key_store (
			key TEXT NOT NULL,
			val BYTEA NOT NULL,
			PRIMARY KEY (key)
		);
		;

		CREATE TABLE IF NOT EXISTS legacy_n__c__ns_req_vals (
			tx_id TEXT NOT NULL PRIMARY KEY,
			request BYTEA NOT NULL,
			metadata BYTEA NOT NULL,
			pp_hash BYTEA NOT NULL,
			rejected BOOL NOT NULL DEFAULT false,
			reason TEXT NOT NULL DEFAULT '',
			status INT NOT NULL,
			status_message TEXT NOT NULL,
			stored_at TIMESTAMP NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_status_storedat_legacy_n__c__ns_req_vals ON legacy_n__c__ns_req_vals ( status, stored_at );
		CREATE INDEX IF NOT EXISTS idx_rejected_storedat_legacy_n__c__ns_req_vals ON legacy_n__c__ns_req_vals ( rejected, stored_at );
	;
