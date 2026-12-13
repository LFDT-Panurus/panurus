/*
Copyright IBM Corp. All Rights Reserved.
SPDX-License-Identifier: Apache-2.0
*/
package common

import (
	common2 "github.com/LFDT-Panurus/panurus/token/services/storage/db/sql/query/common"
)

func NewTestInterpreter() common2.CondInterpreter {
	return newTestInterpreter()
}

const ConfigKeyPoolMetricsInterval = configKeyPoolMetricsInterval
const ConfigKeySkipPrefix = configKeySkipPrefix
const ConfigKeyTableNames = configKeyTableNames

var GetTableNamesWithOverridesSkipPrefix = getTableNamesWithOverridesSkipPrefix
var LoadTableNamesConfig = loadTableNamesConfig
