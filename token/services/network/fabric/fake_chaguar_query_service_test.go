/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package fabric_test

import (
	"context"

	"github.com/LFDT-Panurus/panurus/token/services/network/chaguar/qe"
	fdriver "github.com/hyperledger-labs/fabric-smart-client/platform/fabric/driver"
	sdriver "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/storage/driver"
)

// Only GetStates is used by the Chaguar setup-listener test.
type chaguarQueryService struct {
	qe.QueryService
	states map[sdriver.Namespace]map[sdriver.PKey]fdriver.VaultValue
}

func (s *chaguarQueryService) GetStates(_ context.Context, keys map[sdriver.Namespace][]sdriver.PKey) (map[sdriver.Namespace]map[sdriver.PKey]fdriver.VaultValue, error) {
	result := make(map[sdriver.Namespace]map[sdriver.PKey]fdriver.VaultValue, len(keys))
	for ns, nsKeys := range keys {
		result[ns] = make(map[sdriver.PKey]fdriver.VaultValue, len(nsKeys))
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
