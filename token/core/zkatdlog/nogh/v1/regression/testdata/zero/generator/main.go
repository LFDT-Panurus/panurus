/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	math "github.com/IBM/mathlib"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/crypto/rp"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/internal/benchmark"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/internal/testutils"
	"github.com/LFDT-Panurus/panurus/token/core/zkatdlog/nogh/v1/setup"
	sbenchmark "github.com/LFDT-Panurus/panurus/token/internal/benchmark"
	"github.com/LFDT-Panurus/panurus/token/services/identity/idemixnym"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
)

//go:generate go run . -bits=32,64 -curves=BN254,BLS12_381_BBS_GURVY -num_inputs=1,2 -num_outputs=1,2
//go:generate go run . -proof_type=csp -bits=32,64 -curves=BN254,BLS12_381_BBS_GURVY -num_inputs=1,2 -num_outputs=1,2
//go:generate go run . -generator_domain=regression.domain.v1 -bits=32,64 -curves=BN254,BLS12_381_BBS_GURVY -num_inputs=1 -num_outputs=1
//go:generate go run . -legacy_generators -bits=32,64 -curves=BN254,BLS12_381_BBS_GURVY -num_inputs=1 -num_outputs=1
// The external public parameters are not committed, so their generator runs are disabled. To use
// them, copy them to testdata/external and run:
//   go run . -generators_from=../../external/zkat.json
//   go run . -generators_from=../../external/zkat-2.json
//   go run . -generators_from=../../external/zkat-audit.json

// generatorsFrom selects the parameter-only run that reuses the generators of stored external
// public parameters.
var generatorsFrom = flag.String("generators_from", "", "external public parameters file; generates only the public parameter sets under testdata/generated/custom/<file name>, with its generators")

func main() {
	flag.Parse()
	if *generatorsFrom != "" {
		if err := generateExternalParameterSets(*generatorsFrom); err != nil {
			panic(err)
		}

		return
	}
	if benchmark.GeneratorDomain() != "" || benchmark.LegacyGenerators() {
		if err := generateParameterSets(); err != nil {
			panic(err)
		}

		return
	}
	// The -proof_type flag (registered by the benchmark package) selects the
	// range-proof system: RangeProofType (IPA/bulletproof, the default) or
	// CSPRangeProofType (CSP). CSP vectors are written to a separate `csp`
	// subtree so they never overwrite the IPA vectors.
	proofType := benchmark.ProofType()

	// generate setup
	bits, curves, testCases, err := sbenchmark.GenerateCasesWithDefaults()
	if err != nil {
		panic(err)
	}
	configurations, err := benchmark.NewSetupConfigurationsWithParams(benchmark.SetupParams{
		IdemixTestdataPath: "./../../../../testdata",
		Bits:               bits,
		CurveIDs:           curves,
		OwnerIdentityType:  idemixnym.IdentityType,
		ProofType:          proofType,
	})
	if err != nil {
		panic(err)
	}
	rootDir := "./../../zero"
	if proofType == rp.CSPRangeProofType {
		rootDir = filepath.Join(rootDir, "csp")
	}
	if err := configurations.SaveTo(rootDir); err != nil {
		panic(err)
	}

	for k, configuration := range configurations.Configurations {
		// Create output directory for this configuration
		configDir := filepath.Join(rootDir, k)
		if err := os.MkdirAll(configDir, 0o755); err != nil {
			panic(err)
		}

		// Create a single map to collect all test cases for this configuration
		allTestCases := make(map[string]*testutils.TestCase)

		// Mutex to protect concurrent map writes
		var mu sync.Mutex

		// Generate test cases for all combinations
		for _, testCase := range testCases {
			// Create worker pool with number of CPUs
			numWorkers := runtime.NumCPU()
			taskChan := make(chan int, 64)
			var wg sync.WaitGroup

			// Start workers
			for w := 0; w < numWorkers; w++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for i := range taskChan {
						log.Printf("generate [%d]-th env for [bits=%d,curveID=%d,inputs=%d,outputs=%d]...\n",
							i,
							configuration.Bits, configuration.CurveID, testCase.BenchmarkCase.NumInputs, testCase.BenchmarkCase.NumOutputs,
						)
						env, err := testutils.NewEnv(&sbenchmark.Case{
							Bits:       configuration.Bits,
							CurveID:    configuration.CurveID,
							NumInputs:  testCase.BenchmarkCase.NumInputs,
							NumOutputs: testCase.BenchmarkCase.NumOutputs,
						}, configurations)
						if err != nil {
							panic(err)
						}

						// Convert to test cases with labeled keys
						transferCase, err := env.TransferToTestCase()
						if err != nil {
							panic(err)
						}
						issueCase, err := env.IssueToTestCase()
						if err != nil {
							panic(err)
						}
						redeemCase, err := env.RedeemToTestCase()
						if err != nil {
							panic(err)
						}
						swapCase, err := env.SwapToTestCase()
						if err != nil {
							panic(err)
						}

						// Store in map with labeled keys
						mu.Lock()
						transferKey := fmt.Sprintf("transfers_i%d_o%d_%d", testCase.BenchmarkCase.NumInputs, testCase.BenchmarkCase.NumOutputs, i)
						issueKey := fmt.Sprintf("issues_i%d_o%d_%d", testCase.BenchmarkCase.NumInputs, testCase.BenchmarkCase.NumOutputs, i)
						redeemKey := fmt.Sprintf("redeems_i%d_o%d_%d", testCase.BenchmarkCase.NumInputs, testCase.BenchmarkCase.NumOutputs, i)
						swapKey := fmt.Sprintf("swaps_i%d_o%d_%d", testCase.BenchmarkCase.NumInputs, testCase.BenchmarkCase.NumOutputs, i)

						allTestCases[transferKey] = transferCase
						allTestCases[issueKey] = issueCase
						allTestCases[redeemKey] = redeemCase
						allTestCases[swapKey] = swapCase
						mu.Unlock()
					}
				}()
			}

			// Queue tasks
			for i := range 64 {
				taskChan <- i
			}
			close(taskChan)

			// Wait for all tasks to complete
			wg.Wait()
		}

		// The scenarios below are single fixed-shape fixtures (gaps 1, 4, 5, 6, 7):
		// unlike the transfer/issue/redeem/swap sweep above, they don't depend on
		// num_inputs/num_outputs, so they are generated once per configuration
		// rather than once per input/output combination.
		log.Printf("generating fixed-shape scenario fixtures for configuration %s...\n", k)
		scenarioEnv, err := testutils.NewEnv(&sbenchmark.Case{
			Bits:       configuration.Bits,
			CurveID:    configuration.CurveID,
			NumInputs:  2,
			NumOutputs: 2,
		}, configurations)
		if err != nil {
			panic(err)
		}

		upgradeWitnessCase, err := scenarioEnv.UpgradeWitnessTransferToTestCase()
		if err != nil {
			panic(err)
		}
		pubMetadataIssueCase, err := scenarioEnv.PublicMetadataIssueToTestCase()
		if err != nil {
			panic(err)
		}
		pubMetadataTransferCase, err := scenarioEnv.PublicMetadataTransferToTestCase()
		if err != nil {
			panic(err)
		}
		unclaimedMetadataCase, err := scenarioEnv.UnclaimedMetadataToTestCase()
		if err != nil {
			panic(err)
		}
		multiAuditorCase, err := scenarioEnv.MultiAuditorTransferToTestCase()
		if err != nil {
			panic(err)
		}
		extraSignatureCase, err := scenarioEnv.ExtraSignatureToTestCase()
		if err != nil {
			panic(err)
		}

		allTestCases["upgrade_witness_0"] = upgradeWitnessCase
		allTestCases["pub_metadata_issue_0"] = pubMetadataIssueCase
		allTestCases["pub_metadata_transfer_0"] = pubMetadataTransferCase
		allTestCases["unclaimed_metadata_0"] = unclaimedMetadataCase
		allTestCases["multi_auditor_0"] = multiAuditorCase
		allTestCases["extra_signature_0"] = extraSignatureCase

		// Write single aggregated file for this configuration
		log.Printf("writing aggregated file for configuration %s...\n", k)
		if err := testutils.SaveAggregatedToFile(filepath.Join(configDir, "testdata.json"), allTestCases); err != nil {
			panic(err)
		}
	}

	// Gap 3 (open issuer/auditor policy): a dedicated sibling PP with an empty
	// PP.IssuerIDs, generated as its own configuration set and saved to its own
	// corpus subtree. Issuer policy is orthogonal to the range-proof system, so
	// this is only generated once, for the IPA/bulletproof proof type.
	if proofType == rp.RangeProofType {
		if err := generateOpenPolicyCorpus(bits, curves); err != nil {
			panic(err)
		}
	}
}

// generateOpenPolicyCorpus generates the gap-3 open-issuer-policy corpus
// (open_policy_issue_0 / open_policy_redeem_0 fixtures), one fixture pair per
// bits/curve configuration, saved under testdata/zero/open-policy/<config>/.
func generateOpenPolicyCorpus(bits []uint64, curves []math.CurveID) error {
	openPolicyConfigurations, err := benchmark.NewOpenIssuerPolicySetupConfigurations(benchmark.SetupParams{
		IdemixTestdataPath: "./../../../../testdata",
		Bits:               bits,
		CurveIDs:           curves,
		OwnerIdentityType:  idemixnym.IdentityType,
		ProofType:          rp.RangeProofType,
	})
	if err != nil {
		return err
	}

	openPolicyRootDir := filepath.Join("./../../zero", "open-policy")
	if err := openPolicyConfigurations.SaveTo(openPolicyRootDir); err != nil {
		return err
	}

	for k, configuration := range openPolicyConfigurations.Configurations {
		configDir := filepath.Join(openPolicyRootDir, k)
		if err := os.MkdirAll(configDir, 0o755); err != nil {
			return err
		}

		log.Printf("generating open-policy scenario fixtures for configuration %s...\n", k)
		env, err := testutils.NewOpenPolicyEnv(&sbenchmark.Case{
			Bits:       configuration.Bits,
			CurveID:    configuration.CurveID,
			NumInputs:  1,
			NumOutputs: 2,
		}, openPolicyConfigurations)
		if err != nil {
			return err
		}

		issueCase, err := env.OpenPolicyIssueToTestCase()
		if err != nil {
			return err
		}
		redeemCase, err := env.OpenPolicyRedeemToTestCase()
		if err != nil {
			return err
		}

		allTestCases := map[string]*testutils.TestCase{
			"open_policy_issue_0":  issueCase,
			"open_policy_redeem_0": redeemCase,
		}

		log.Printf("writing aggregated file for open-policy configuration %s...\n", k)
		if err := testutils.SaveAggregatedToFile(filepath.Join(configDir, "testdata.json"), allTestCases); err != nil {
			return err
		}
	}

	return nil
}

// generateParameterSets writes only the public parameter sets, with the signers that
// are registered in them, under testdata/generated/<mode>/<proof>/<config>/, where mode
// is domain or legacy and proof is ipa, csp, or open-policy (IPA proof, empty issuer
// policy). It is selected by -generator_domain or -legacy_generators.
func generateParameterSets() error {
	domain, legacy := benchmark.GeneratorDomain(), benchmark.LegacyGenerators()
	if domain != "" && legacy {
		return errors.New("-generator_domain and -legacy_generators are mutually exclusive")
	}
	bits, curves, _, err := sbenchmark.GenerateCasesWithDefaults()
	if err != nil {
		return err
	}

	mode := "domain"
	params := benchmark.SetupParams{
		IdemixTestdataPath: "./../../../../testdata",
		Bits:               bits,
		CurveIDs:           curves,
		OwnerIdentityType:  idemixnym.IdentityType,
		GeneratorDomain:    domain,
	}
	if legacy {
		mode = "legacy"
		params.Customize = benchmark.UseLegacyGenerators
	}
	root := filepath.Join("./../../generated", mode)

	for _, proof := range []struct {
		name      string
		proofType rp.ProofType
		open      bool
	}{
		{"ipa", rp.RangeProofType, false},
		{"csp", rp.CSPRangeProofType, false},
		{"open-policy", rp.RangeProofType, true},
	} {
		params.ProofType = proof.proofType
		newConfigurations := benchmark.NewSetupConfigurationsWithParams
		if proof.open {
			newConfigurations = benchmark.NewOpenIssuerPolicySetupConfigurations
		}
		configurations, err := newConfigurations(params)
		if err != nil {
			return err
		}
		if err := configurations.SaveWithSignersTo(filepath.Join(root, proof.name)); err != nil {
			return err
		}
	}

	return nil
}

// generateExternalParameterSets writes the public parameter sets, with the signers that are
// registered in them, under testdata/generated/custom/<name>/<proof>/<config>/, where name is the base
// name of file without extension. The sets reuse the generators and the generator domain of the
// public parameters in file, and its bit length and curve. They are generated only for the
// range-proof systems that file has: ipa and open-policy for IPA, csp for CSP.
func generateExternalParameterSets(file string) error {
	if benchmark.GeneratorDomain() != "" || benchmark.LegacyGenerators() {
		return errors.New("-generators_from, -generator_domain and -legacy_generators are mutually exclusive")
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return errors.Wrapf(err, "failed reading [%s]", file)
	}
	src, err := setup.NewPublicParamsFromBytes(raw, setup.DLogNoGHDriverName, setup.ProtocolV1)
	if err != nil {
		return errors.Wrapf(err, "failed deserializing [%s]", file)
	}
	if err := src.Validate(); err != nil {
		return errors.Wrapf(err, "invalid public parameters [%s]", file)
	}

	params := benchmark.SetupParams{
		IdemixTestdataPath: "./../../../../testdata",
		Bits:               []uint64{src.BitLength()},
		CurveIDs:           []math.CurveID{src.Curve},
		OwnerIdentityType:  idemixnym.IdentityType,
		GeneratorDomain:    src.GeneratorDomain,
		Customize:          func(pp *setup.PublicParams) error { return useGeneratorsOf(pp, src) },
	}
	name := strings.TrimSuffix(filepath.Base(file), filepath.Ext(file))
	root := filepath.Join("./../../generated", "custom", name)

	for _, proof := range []struct {
		name      string
		proofType rp.ProofType
		open      bool
		present   bool
	}{
		{"ipa", rp.RangeProofType, false, src.RangeProofParams != nil},
		{"csp", rp.CSPRangeProofType, false, src.CSPRangeProofParams != nil},
		{"open-policy", rp.RangeProofType, true, src.RangeProofParams != nil},
	} {
		if !proof.present {
			continue
		}
		params.ProofType = proof.proofType
		newConfigurations := benchmark.NewSetupConfigurationsWithParams
		if proof.open {
			newConfigurations = benchmark.NewOpenIssuerPolicySetupConfigurations
		}
		configurations, err := newConfigurations(params)
		if err != nil {
			return err
		}
		if err := configurations.SaveWithSignersTo(filepath.Join(root, proof.name)); err != nil {
			return err
		}
	}

	return nil
}

// useGeneratorsOf replaces the Pedersen and range-proof generators of pp with those of src. It
// keeps only the range-proof system of pp, which src must have.
func useGeneratorsOf(pp, src *setup.PublicParams) error {
	if len(pp.PedersenGenerators) != len(src.PedersenGenerators) {
		return errors.Errorf("pedersen generators: got [%d], expected [%d]", len(src.PedersenGenerators), len(pp.PedersenGenerators))
	}
	copy(pp.PedersenGenerators, src.PedersenGenerators)
	if pp.RangeProofParams != nil {
		if src.RangeProofParams == nil {
			return errors.New("source has no range proof parameters")
		}
		rpp := *src.RangeProofParams
		pp.RangeProofParams = &rpp
	}
	if pp.CSPRangeProofParams != nil {
		if src.CSPRangeProofParams == nil {
			return errors.New("source has no csp range proof parameters")
		}
		cpp := *src.CSPRangeProofParams
		pp.CSPRangeProofParams = &cpp
	}
	pp.GeneratorDomain = src.GeneratorDomain

	return pp.Validate()
}
