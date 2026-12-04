/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package common

import "github.com/LFDT-Panurus/panurus/token/core/common/crypto/fiatshamir"

// Transcript is an alias for fiatshamir.Transcript, kept so that existing
// zkatdlog call sites (common.Transcript{Curve: ...}, *common.Transcript)
// compile unchanged. New code should use fiatshamir.Transcript directly.
type Transcript = fiatshamir.Transcript
