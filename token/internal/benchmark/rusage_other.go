//go:build !unix

/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package benchmark

import "time"

func readProcessCPUTime() (time.Duration, bool) {
	return 0, false
}
