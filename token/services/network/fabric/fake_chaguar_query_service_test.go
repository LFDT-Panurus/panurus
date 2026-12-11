/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package fabric_test

import (
	"context"

	"github.com/LFDT-Panurus/panurus/token/services/network/chaguar/qe"
	fdriver "github.com/hyperledger-labs/fabric-smart-client/platform/common/driver"
)

// Only GetStates is used by the Chaguar setup-listener test.
type chaguarQueryService struct {
	qe.QueryService
	states map[fdriver.Namespace]map[fdriver.PKey]fdriver.VaultValue
}

func (s *chaguarQueryService) GetStates(_ context.Context, keys map[fdriver.Namespace][]fdriver.PKey) (map[fdriver.Namespace]map[fdriver.PKey]fdriver.VaultValue, error) {
	result := make(map[fdriver.Namespace]map[fdriver.PKey]fdriver.VaultValue, len(keys))
	for ns, nsKeys := range keys {
		result[ns] = make(map[fdriver.PKey]fdriver.VaultValue, len(nsKeys))
		for _, key := range nsKeys {
			if value, ok := s.states[ns][key]; ok {
				result[ns][key] = value
			}
		}
	}

	return result, nil
}

type chaguarQueryServiceProvider struct {
	service qe.QueryService
}

func (p *chaguarQueryServiceProvider) Get(string, string) (qe.QueryService, error) { //nolint:ireturn // implements qe.QueryServiceProvider
	return p.service, nil
}
