/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// Command tool is a main package: its exported identifiers are not API.
package main

import "example.com/m/internal/in"

// Exported names an internal type, but main packages cannot be imported.
func Exported(in.T) {}

func main() { Exported(in.T{}) }
