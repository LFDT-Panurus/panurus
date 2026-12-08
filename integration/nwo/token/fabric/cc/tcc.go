/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package cc

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/template"

	common2 "github.com/LFDT-Panurus/panurus/integration/nwo/token/common"
	"github.com/LFDT-Panurus/panurus/integration/nwo/token/fabric"
	topology3 "github.com/LFDT-Panurus/panurus/integration/nwo/token/topology"
	"github.com/LFDT-Panurus/panurus/token/services/logging"
	"github.com/LFDT-Panurus/panurus/token/services/network/fabric/tcc/ccpackage"
	"github.com/hyperledger-labs/fabric-smart-client/integration/nwo/fabric/packager"
	"github.com/hyperledger-labs/fabric-smart-client/integration/nwo/fabric/topology"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/onsi/gomega"
)

const (
	// DefaultTokenChaincode is the default path to the token chaincode.
	// #nosec G101 no passwords here
	DefaultTokenChaincode = ccpackage.ChaincodePath
	// DefaultTokenChaincodeParamsReplaceSuffix is the path suffix of the file
	// holding the public parameters of the token chaincode.
	DefaultTokenChaincodeParamsReplaceSuffix = ccpackage.ParamsFileSuffix
)

var logger = logging.MustGetLogger()

type fabricPlatform interface {
	Topology() *topology.Topology
	UpdateChaincode(name string, version string, opts ...topology.NamespaceOption)
}

type TCC struct {
	Chaincode *topology.ChannelChaincode
}

type GenericBackend struct {
	TokenChaincodePath                string
	TokenChaincodeParamsReplaceSuffix string
	TokenPlatform                     common2.TokenPlatform

	// SkipPaths is a list of substrings that if contained in a path will make that path to be skipped
	SkipPaths []string
}

func NewDefaultGenericBackend(tokenPlatform common2.TokenPlatform) *GenericBackend {
	return NewGenericBackend(
		DefaultTokenChaincode,
		DefaultTokenChaincodeParamsReplaceSuffix,
		tokenPlatform,
	)
}

func NewGenericBackend(tokenChaincodePath string, tokenChaincodeParamsReplaceSuffix string, tokenPlatform common2.TokenPlatform) *GenericBackend {
	return &GenericBackend{TokenChaincodePath: tokenChaincodePath, TokenChaincodeParamsReplaceSuffix: tokenChaincodeParamsReplaceSuffix, TokenPlatform: tokenPlatform}
}

func (p *GenericBackend) PrepareNamespace(tms *topology3.TMS) {
	if tms.Transient {
		return
	}

	orgs := fabric.GetOrgs(tms)
	gomega.Expect(orgs).ToNot(gomega.BeEmpty(), "missing orgs for tms [%s:%s:%s:%s:%s]", tms.Network, tms.Channel, tms.Namespace, tms.Driver, tms.Alias)

	// Standard Chaincode
	policy := namespacePolicy(tms, orgs)

	var peers []string
	for _, org := range orgs {
		for _, peer := range p.Fabric(tms).Topology().Peers {
			if peer.Organization == org {
				peers = append(peers, peer.Name)
			}
		}
	}

	cc, _ := p.tccSetup(tms, &topology.ChannelChaincode{
		Chaincode: topology.Chaincode{
			Name:            tms.Namespace,
			Version:         "Version-0.0",
			Sequence:        "1",
			InitRequired:    true,
			Path:            p.TokenChaincodePath,
			Lang:            "golang",
			Label:           tms.Namespace,
			SignaturePolicy: policy,
		},
		Channel: tms.Channel,
		Peers:   peers,
	})
	p.Fabric(tms).Topology().AddChaincode(cc)
}

// namespacePolicy returns the endorsement policy for the token namespace of tms: the raw
// policy DSL string configured with fabric.WithNamespacePolicy, which the Chaguar backend
// also reads, or unanimity over orgs when none is configured.
func namespacePolicy(tms *topology3.TMS, orgs []string) string {
	if policy := fabric.GetNamespacePolicy(tms); len(policy) > 0 {
		return policy
	}

	members := make([]string, len(orgs))
	for i, org := range orgs {
		members[i] = "'" + org + "MSP.member'"
	}

	return "AND (" + strings.Join(members, ",") + ")"
}

// InstallPublicParams does nothing, cause the chaincode initialization is done already in
// the fabric platform.
func (p *GenericBackend) InstallPublicParams(tms *topology3.TMS, raw []byte) error {
	return nil
}

// UpdatePublicParams repackages the token chaincode of tms with the given public parameters
// and upgrades it, returning any failure as an error.
func (p *GenericBackend) UpdatePublicParams(tms *topology3.TMS, ppRaw []byte) error {
	var cc *topology.ChannelChaincode
	for _, chaincode := range p.Fabric(tms).Topology().Chaincodes {
		if chaincode.Chaincode.Name == tms.Namespace {
			cc = chaincode

			break
		}
	}
	if cc == nil {
		return errors.Errorf("failed to find chaincode [%s]", tms.Namespace)
	}

	packageDir := filepath.Join(
		p.TokenPlatform.GetContext().RootDir(),
		"token",
		"chaincodes",
		"tcc",
		tms.Network,
		tms.Channel,
		tms.Namespace,
	)
	newChaincodeVersion := cc.Chaincode.Version + ".1"
	packageFile := filepath.Join(
		packageDir,
		cc.Chaincode.Name+newChaincodeVersion+".tar.gz",
	)
	if err := os.MkdirAll(packageDir, 0750); err != nil {
		return errors.Wrapf(err, "failed creating package dir [%s]", packageDir)
	}

	paramsFile := PublicParamsTemplate(ppRaw)

	srcPath, err := packagerPath(cc.Chaincode.Path)
	if err != nil {
		return errors.Wrapf(err, "failed resolving chaincode source [%s]", cc.Chaincode.Path)
	}
	err = packager.New().PackageChaincode(
		srcPath,
		cc.Chaincode.Lang,
		cc.Chaincode.Label,
		packageFile,
		func(filePath string, fileName string) (string, []byte) {
			if strings.HasSuffix(filePath, p.TokenChaincodeParamsReplaceSuffix) {
				logger.Debugf("replace [%s:%s]? Yes, this is tcc params", filePath, fileName)

				return "", paramsFile.Bytes()
			}

			for _, skipPath := range p.SkipPaths {
				if strings.Contains(filePath, skipPath) {
					logger.Debugf("skipping [%s:%s]? Yes", filePath, fileName)

					return "", []byte{0}
				}
			}

			return "", nil
		},
	)
	if err != nil {
		return errors.Wrapf(err, "failed packaging chaincode [%s]", cc.Chaincode.Name)
	}
	cc.Chaincode.PackageFile = packageFile
	p.Fabric(tms).UpdateChaincode(cc.Chaincode.Name,
		newChaincodeVersion,
		topology.WithLegacyChaincode(cc.Chaincode.Path),
		topology.WithPackageFile(cc.Chaincode.PackageFile))

	return nil
}

func (p *GenericBackend) tccSetup(tms *topology3.TMS, cc *topology.ChannelChaincode) (*topology.ChannelChaincode, uint16) {
	// Load public parameters
	logger.Debugf("tcc setup, reading public parameters from [%s]", p.TokenPlatform.PublicParametersFile(tms))
	ppRaw, err := os.ReadFile(p.TokenPlatform.PublicParametersFile(tms))
	gomega.Expect(err).ToNot(gomega.HaveOccurred())

	// produce chaincode package
	packageDir := filepath.Join(
		p.TokenPlatform.GetContext().RootDir(),
		"token",
		"chaincodes",
		"tcc",
		tms.Network,
		tms.Channel,
		tms.Namespace,
	)
	packageFile := filepath.Join(
		packageDir,
		cc.Chaincode.Name+".tar.gz",
	)
	gomega.Expect(os.MkdirAll(packageDir, 0750)).ToNot(gomega.HaveOccurred())
	paramsFile := PublicParamsTemplate(ppRaw)
	port := p.TokenPlatform.GetContext().ReservePort()

	srcPath, err := packagerPath(cc.Chaincode.Path)
	gomega.Expect(err).ToNot(gomega.HaveOccurred())
	err = packager.New().PackageChaincode(
		srcPath,
		cc.Chaincode.Lang,
		cc.Chaincode.Label,
		packageFile,
		func(filePath string, fileName string) (string, []byte) {
			// logger.Infof("replace [%s:%s]?", s, s2)
			// Is the public params?
			if strings.HasSuffix(filePath, p.TokenChaincodeParamsReplaceSuffix) {
				logger.Debugf("replace [%s:%s]? Yes, this is tcc params", filePath, fileName)

				return "", paramsFile.Bytes()
			}

			for _, skipPath := range p.SkipPaths {
				if strings.Contains(filePath, skipPath) {
					logger.Debugf("skipping [%s:%s]? Yes", filePath, fileName)

					return "", []byte{0}
				}
			}

			// Is connection.json?
			if filePath == fileName && filePath == "connection.json" {
				// Connection holds the path and type for a chaincode package
				type Connection struct {
					Address     string `json:"address"`
					DialTimeout string `json:"dial_timeout"`
					TLSRequired bool   `json:"tls_required"`
				}
				connection := &Connection{
					Address:     p.TokenChaincodeServerAddr(port),
					DialTimeout: "10s",
					TLSRequired: false,
				}
				raw, err := json.Marshal(connection)
				if err != nil {
					panic("failed to marshal chaincode package connection into JSON")
				}

				return "", raw
			}

			return "", nil
		},
	)
	gomega.Expect(err).ToNot(gomega.HaveOccurred())

	cc.Chaincode.Ctor = `{"Args":["init"]}`
	cc.Chaincode.PackageFile = packageFile

	return cc, port
}

func (p *GenericBackend) TCCCtor(tms *topology3.TMS) string {
	logger.Debugf("tcc setup, reading public parameters for setting up CTOR [%s]", p.TokenPlatform.PublicParametersFile(tms))
	ppRaw, err := os.ReadFile(p.TokenPlatform.PublicParametersFile(tms))
	gomega.Expect(err).ToNot(gomega.HaveOccurred())

	return fmt.Sprintf(`{"Args":["init", "%s"]}`, base64.StdEncoding.EncodeToString(ppRaw))
}

func (p *GenericBackend) TokenChaincodeServerAddr(port uint16) string {
	return fmt.Sprintf("127.0.0.1:%d", port)
}

func (p *GenericBackend) Fabric(tms *topology3.TMS) fabricPlatform {
	return p.TokenPlatform.GetContext().PlatformByName(tms.Network).(fabricPlatform)
}

func PublicParamsTemplate(ppRaw []byte) *bytes.Buffer {
	t, err := template.New("node").Funcs(template.FuncMap{
		"Params": func() string { return base64.StdEncoding.EncodeToString(ppRaw) },
	}).Parse(DefaultParams)
	gomega.Expect(err).ToNot(gomega.HaveOccurred())
	paramsFile := bytes.NewBuffer(nil)
	err = t.Execute(io.MultiWriter(paramsFile), nil)
	gomega.Expect(err).ToNot(gomega.HaveOccurred())

	return paramsFile
}
