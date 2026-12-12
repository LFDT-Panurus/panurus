/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package identityconfigs

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/x509"
	"database/sql"
	"encoding/hex"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"

	dbdriver "github.com/LFDT-Panurus/panurus/token/services/storage/db/driver"

	"github.com/LFDT-Panurus/panurus/cmd/skicleanup/cobra/internal/skistest"
	idemixcrypto "github.com/LFDT-Panurus/panurus/token/services/identity/idemix/crypto"
	idemixconfig "github.com/LFDT-Panurus/panurus/token/services/identity/idemix/crypto/protos-go/config"
	x509crypto "github.com/LFDT-Panurus/panurus/token/services/identity/x509/crypto"
	sqlcommon "github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/common"
	"github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/sqlite"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/proto"
	fscSqlite "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver/sql/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const certPath = "../../../../token/services/identity/x509/testdata/msp/signcerts/auditor.org1.example.com-cert.pem"

func execCmd(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	var out, errOut bytes.Buffer
	cmd := Cmd()
	cmd.SetArgs(args)
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	err = cmd.Execute()

	return out.String(), errOut.String(), err
}

func x509Raw(t *testing.T) ([]byte, string) {
	t.Helper()
	pemBytes, err := os.ReadFile(filepath.Clean(certPath))
	require.NoError(t, err)
	block, _ := pem.Decode(pemBytes)
	cert, err := x509.ParseCertificate(block.Bytes)
	require.NoError(t, err)
	ecdhKey, err := cert.PublicKey.(*ecdsa.PublicKey).ECDH()
	require.NoError(t, err)
	h := sha256.Sum256(ecdhKey.Bytes())
	raw, err := x509crypto.MarshalConfig(&x509crypto.Config{
		SigningIdentity: &x509crypto.SigningIdentityInfo{PublicSigner: pemBytes},
	})
	require.NoError(t, err)

	return raw, hex.EncodeToString(h[:])
}

func idemixRaw(t *testing.T, signer *idemixconfig.IdemixSignerConfig) []byte {
	t.Helper()
	raw, err := proto.Marshal(&idemixconfig.IdemixConfig{
		Version: idemixcrypto.ProtobufProtocolVersionV1, Ipk: []byte("ipk"), Signer: signer,
	})
	require.NoError(t, err)

	return raw
}

func newDB(t *testing.T, rows ...dbdriver.IdentityConfiguration) *skistest.DB {
	t.Helper()
	db := skistest.NewDB(t)
	require.NoError(t, db.Identity.CreateSchema())
	for _, r := range rows {
		require.NoError(t, db.Identity.AddConfiguration(t.Context(), r))
	}

	return db
}

func TestCmd_ListsAllTypes(t *testing.T) {
	x509raw, x509ski := x509Raw(t)
	db := newDB(t,
		dbdriver.IdentityConfiguration{ID: "alice", Type: "owner", URL: "/a", Raw: x509raw},
		dbdriver.IdentityConfiguration{ID: "bob", Type: "issuer", URL: "/b", Raw: x509raw},
		dbdriver.IdentityConfiguration{ID: "carol", Type: "owner", URL: "/c", Raw: idemixRaw(t, &idemixconfig.IdemixSignerConfig{Ski: []byte{0xca, 0xfe}})},
	)

	stdout, stderr, err := execCmd(t, "--config", db.ConfigPath)
	require.NoError(t, err)
	assert.Equal(t,
		"[alice][owner][/a]: ["+x509ski+"]\n"+
			"[bob][issuer][/b]: ["+x509ski+"]\n"+
			"[carol][owner][/c]: [cafe]\n", stdout)
	assert.Contains(t, stderr, "identity configurations: 3")
	assert.Contains(t, stderr, "warnings: 0")
}

func TestCmd_EmptyListAndBadRowsDoNotStop(t *testing.T) {
	x509raw, x509ski := x509Raw(t)
	db := newDB(t,
		dbdriver.IdentityConfiguration{ID: "a-empty", Type: "owner", URL: "/1", Raw: nil},
		dbdriver.IdentityConfiguration{ID: "b-garbage", Type: "owner", URL: "/2", Raw: []byte{0xff, 0x01, 0x02}},
		dbdriver.IdentityConfiguration{ID: "c-noski", Type: "owner", URL: "/3", Raw: idemixRaw(t, &idemixconfig.IdemixSignerConfig{Sk: []byte("sk")})},
		dbdriver.IdentityConfiguration{ID: "d-ok", Type: "auditor", URL: "/4", Raw: x509raw},
	)

	stdout, stderr, err := execCmd(t, "--config", db.ConfigPath)
	require.NoError(t, err)
	assert.Equal(t,
		"[a-empty][owner][/1]: []\n"+
			"[b-garbage][owner][/2]: []\n"+
			"[c-noski][owner][/3]: []\n"+
			"[d-ok][auditor][/4]: ["+x509ski+"]\n", stdout)
	assert.NotContains(t, stdout, "WARN")
	assert.Contains(t, stderr, "WARN: identity-config [b-garbage][owner][/2]")
	assert.Contains(t, stderr, "WARN: identity-config [c-noski][owner][/3]")
	assert.NotContains(t, stderr, "a-empty")
	assert.Contains(t, stderr, "warnings: 2")
	assert.Contains(t, stderr, "with SKIs: 1")
}

func TestCmd_SKIsOnly(t *testing.T) {
	x509raw, x509ski := x509Raw(t)
	db := newDB(t,
		dbdriver.IdentityConfiguration{ID: "a", Type: "owner", URL: "/1", Raw: x509raw},
		dbdriver.IdentityConfiguration{ID: "b", Type: "issuer", URL: "/2", Raw: x509raw},
		dbdriver.IdentityConfiguration{ID: "c", Type: "owner", URL: "/3", Raw: idemixRaw(t, &idemixconfig.IdemixSignerConfig{Ski: []byte{0x00, 0x01}})},
		dbdriver.IdentityConfiguration{ID: "d", Type: "owner", URL: "/4", Raw: []byte{0xff}},
	)

	stdout, stderr, err := execCmd(t, "--config", db.ConfigPath, "--skis-only")
	require.NoError(t, err)
	assert.Equal(t, "0001\n"+x509ski+"\n", stdout, "sorted and de-duplicated")
	assert.Contains(t, stderr, "WARN: identity-config [d]")
}

func TestCmd_EmptyTable(t *testing.T) {
	db := newDB(t)

	stdout, stderr, err := execCmd(t, "--config", db.ConfigPath)
	require.NoError(t, err)
	assert.Empty(t, stdout)
	assert.Contains(t, stderr, "identity configurations: 0")

	stdout, _, err = execCmd(t, "--config", db.ConfigPath, "--skis-only")
	require.NoError(t, err)
	assert.Empty(t, stdout)
}

func TestCmd_MissingConfigFlag(t *testing.T) {
	_, _, err := execCmd(t)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "config")
}

func TestCmd_ReadOnly(t *testing.T) {
	db := newDB(t, dbdriver.IdentityConfiguration{ID: "a", Type: "owner", URL: "/1", Raw: []byte{0xff}})
	_, _, err := execCmd(t, "--config", db.ConfigPath)
	require.NoError(t, err)

	it, err := db.Identity.IteratorAllConfigurations(t.Context())
	require.NoError(t, err)
	defer it.Close()
	c, err := it.Next()
	require.NoError(t, err)
	require.NotNil(t, c)
	assert.Equal(t, []byte{0xff}, c.Raw)
}

func TestCmd_OrderedByIDTypeURL(t *testing.T) {
	db := newDB(t,
		dbdriver.IdentityConfiguration{ID: "b", Type: "owner", URL: "/1"},
		dbdriver.IdentityConfiguration{ID: "a", Type: "owner", URL: "/2"},
		dbdriver.IdentityConfiguration{ID: "a", Type: "owner", URL: "/1"},
		dbdriver.IdentityConfiguration{ID: "a", Type: "issuer", URL: "/9"},
	)

	stdout, _, err := execCmd(t, "--config", db.ConfigPath)
	require.NoError(t, err)
	assert.Equal(t,
		"[a][issuer][/9]: []\n"+
			"[a][owner][/1]: []\n"+
			"[a][owner][/2]: []\n"+
			"[b][owner][/1]: []\n", stdout)
}

func TestCmd_TableReadFailure(t *testing.T) {
	db := skistest.NewDB(t) // schema not created: the query fails

	_, _, err := execCmd(t, "--config", db.ConfigPath)
	require.Error(t, err)
}

func TestCmd_IterationErrorFails(t *testing.T) {
	db := newDB(t)
	tbl := db.TableNames.IdentityConfigurations
	// Rebuild the table without NOT NULL so that a row can fail to scan into a string.
	for _, stmt := range []string{
		"DROP TABLE " + tbl,
		"CREATE TABLE " + tbl + " (id TEXT, type TEXT, url TEXT, conf BYTEA, raw BYTEA, conf_id TEXT)",
		"INSERT INTO " + tbl + " (id, type, url, conf_id) VALUES ('a', 'owner', '/1', 'c1')",
		"INSERT INTO " + tbl + " (id, type, url, conf_id) VALUES ('b', NULL, '/2', 'c2')",
	} {
		_, err := db.ReadDB.ExecContext(t.Context(), stmt)
		require.NoError(t, err)
	}

	stdout, _, err := execCmd(t, "--config", db.ConfigPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to read identity configurations")
	assert.Empty(t, stdout, "no partial output")
}

func TestCmd_OutputFileMatchesStdout(t *testing.T) {
	x509raw, _ := x509Raw(t)
	db := newDB(t, dbdriver.IdentityConfiguration{ID: "alice", Type: "owner", URL: "/a", Raw: x509raw})
	out := filepath.Join(t.TempDir(), "configs.txt")

	stdout, _, err := execCmd(t, "--config", db.ConfigPath, "--output", out)
	require.NoError(t, err)

	content, err := os.ReadFile(out)
	require.NoError(t, err)
	assert.Equal(t, stdout, string(content))
	assert.NotEmpty(t, content)
	fi, err := os.Stat(out)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm())
}

func TestCmd_OutputFileSKIsOnly(t *testing.T) {
	x509raw, x509ski := x509Raw(t)
	db := newDB(t, dbdriver.IdentityConfiguration{ID: "alice", Type: "owner", URL: "/a", Raw: x509raw})
	out := filepath.Join(t.TempDir(), "skis.txt")

	_, _, err := execCmd(t, "--config", db.ConfigPath, "--skis-only", "--output", out)
	require.NoError(t, err)

	content, err := os.ReadFile(out)
	require.NoError(t, err)
	assert.Equal(t, x509ski+"\n", string(content))
}

func TestCmd_OutputFileOverwrites(t *testing.T) {
	db := newDB(t)
	out := filepath.Join(t.TempDir(), "configs.txt")
	require.NoError(t, os.WriteFile(out, []byte("old content that is longer than the new output\n"), 0o644))

	_, _, err := execCmd(t, "--config", db.ConfigPath, "--output", out)
	require.NoError(t, err)

	content, err := os.ReadFile(out)
	require.NoError(t, err)
	assert.Empty(t, content)
}

func TestCmd_OutputIsDirectory(t *testing.T) {
	db := newDB(t)

	stdout, _, err := execCmd(t, "--config", db.ConfigPath, "--output", t.TempDir())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "is a directory")
	assert.Empty(t, stdout)
}

func TestCmd_OutputDashRejected(t *testing.T) {
	db := newDB(t)
	t.Chdir(t.TempDir())

	stdout, _, err := execCmd(t, "--config", db.ConfigPath, "--output", "-")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--output - is not supported")
	assert.Empty(t, stdout)
	entries, err := os.ReadDir(".")
	require.NoError(t, err)
	assert.Empty(t, entries)
}

func TestCmd_FileWriteFailsAfterStdout(t *testing.T) {
	x509raw, _ := x509Raw(t)
	db := newDB(t, dbdriver.IdentityConfiguration{ID: "alice", Type: "owner", URL: "/a", Raw: x509raw})
	out := filepath.Join(t.TempDir(), "missing", "configs.txt")

	stdout, _, err := execCmd(t, "--config", db.ConfigPath, "--output", out)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "write output to ["+out+"]")
	assert.Contains(t, stdout, "[alice][owner][/a]")
}

func TestCmd_StdoutWriteError(t *testing.T) {
	db := newDB(t)
	dir := t.TempDir()
	out := filepath.Join(dir, "configs.txt")

	cmd := Cmd()
	cmd.SetArgs([]string{"--config", db.ConfigPath, "--output", out})
	cmd.SetOut(skistest.FailingWriter{})
	cmd.SetErr(&bytes.Buffer{})
	err := cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "write output to stdout")
	_, statErr := os.Stat(out)
	assert.True(t, os.IsNotExist(statErr), "file not written")
}

func TestCmd_NoOutputFileOnReadError(t *testing.T) {
	db := skistest.NewDB(t) // schema not created: the query fails
	dir := t.TempDir()
	out := filepath.Join(dir, "configs.txt")
	require.NoError(t, os.WriteFile(out, []byte("previous\n"), 0o600))

	_, _, err := execCmd(t, "--config", db.ConfigPath, "--output", out)
	require.Error(t, err)
	content, err := os.ReadFile(out)
	require.NoError(t, err)
	assert.Equal(t, "previous\n", string(content), "existing file untouched")
}

func TestCmd_OutputSymlinkReplaced(t *testing.T) {
	db := newDB(t)
	dir := t.TempDir()
	target := filepath.Join(dir, "target.txt")
	link := filepath.Join(dir, "link.txt")
	require.NoError(t, os.WriteFile(target, []byte("old\n"), 0o600))
	require.NoError(t, os.Symlink(target, link))

	_, _, err := execCmd(t, "--config", db.ConfigPath, "--output", link)
	require.NoError(t, err)

	fi, err := os.Lstat(link)
	require.NoError(t, err)
	assert.True(t, fi.Mode().IsRegular())
	content, err := os.ReadFile(target)
	require.NoError(t, err)
	assert.Equal(t, "old\n", string(content), "symlink target untouched")
}

// The id_cfgs table name override in the config selects the table that is read.
func TestCmd_TableNameOverride(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "data.db")
	configPath := filepath.Join(dir, "config.yaml")
	require.NoError(t, os.WriteFile(configPath, []byte("driver: sqlite\ndataSource: "+path+"\ntableNames:\n  id_cfgs: custom_cfgs\n"), 0o600))

	db, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	tables, err := sqlcommon.GetTableNamesWithConfig("", sqlcommon.StorageConfig{TableNames: map[string]string{"id_cfgs": "custom_cfgs"}})
	require.NoError(t, err)
	require.Contains(t, tables.IdentityConfigurations, "custom_cfgs")
	store, err := sqlcommon.NewNoCacheIdentityStore(db, db, tables, sqlite.NewConditionInterpreter(), &fscSqlite.ErrorMapper{}, 0)
	require.NoError(t, err)
	require.NoError(t, store.CreateSchema())
	require.NoError(t, store.AddConfiguration(t.Context(), dbdriver.IdentityConfiguration{ID: "alice", Type: "owner", URL: "/a"}))

	stdout, _, err := execCmd(t, "--config", configPath)
	require.NoError(t, err)
	assert.Equal(t, "[alice][owner][/a]: []\n", stdout)

	// Without the override the default table is read: it does not exist.
	require.NoError(t, os.WriteFile(configPath, []byte("driver: sqlite\ndataSource: "+path+"\n"), 0o600))
	_, _, err = execCmd(t, "--config", configPath)
	require.Error(t, err)
}
