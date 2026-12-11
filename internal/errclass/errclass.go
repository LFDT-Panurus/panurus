/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

// Package errclass builds detail sentinels that belong to an exported class sentinel.
//
// A package exports a few class sentinels (for example issue.ErrInvalidIssue) and keeps the
// per-check detail sentinels unexported. Each detail is built with New, so a caller matches the
// class with errors.Is while the package's own tests still match the detail.
//
// Mark puts an error that is not a sentinel, such as a decoding error, in a class at an API
// boundary, without changing its message.
//
// The package imports only the standard library, so the token API packages may use it too.
package errclass

import "errors"

// New returns a sentinel whose Error() is msg and that unwraps to class, so errors.Is matches
// both the returned error and class. The message does not repeat the class: wrap the error
// with context as usual.
func New(class error, msg string) error {
	return &detail{msg: msg, class: class}
}

type detail struct {
	msg   string
	class error
}

func (d *detail) Error() string { return d.msg }

func (d *detail) Unwrap() error { return d.class }

// Mark returns err in class: its Error() is err.Error(), and errors.Is matches class as well as
// err and every error that err wraps. Mark returns err unchanged when it is nil or already in class.
func Mark(err, class error) error {
	if err == nil || errors.Is(err, class) {
		return err
	}

	return &marked{err: err, class: class}
}

type marked struct {
	err   error
	class error
}

func (m *marked) Error() string { return m.err.Error() }

func (m *marked) Unwrap() []error { return []error{m.err, m.class} }
