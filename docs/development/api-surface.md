# API Surface Checks

Every exported identifier of a public package is a compatibility promise.
`make api-surface-check` keeps that set from growing without anyone noticing, and from naming
types that callers cannot use (issue #2738, part of the API-reduction epic #2728).

```bash
make api-surface-check     # compare against the baselines in ci/apisurface
make api-surface-baseline  # rewrite the baselines from the working tree
```

The check is part of `make checks-heavy`, so CI runs it in the `lint` job. It type-checks every
tracked module except `tools` (with test files), so it takes about 10 s with a warm build cache.
The tool is `ci/scripts/internal/apisurface`, built on
[`golang.org/x/tools/go/packages`](https://pkg.go.dev/golang.org/x/tools/go/packages).

A *public package* is a package whose import path has no `internal` element and whose name is
not `main`.

## The checks

### No public signature names an `internal/` type

An exported identifier of a public package must not name a type declared in an `internal/`
package. The code builds, but callers outside the module cannot declare a variable of that type,
so the API is only partly usable.

The check looks at function and method signatures, the types of variables and constants, the
exported fields of struct types, the methods of interfaces, the method set of `*T` (promoted
methods included) and type-parameter constraints. It follows pointers, slices, maps, channels,
function types and type arguments, but not the definition of another named type: that type is
checked where it is declared.

An exported **alias** is the way to re-export an internal type on purpose:

```go
// NamedFactory registers a view factory under a name, for SetupNodeP2P.
type NamedFactory = fscbench.NamedFactory

func SetupNodeP2P(confPath string, factories ...NamedFactory) (*fscnode.Node, error)
```

The check has no baseline: every finding fails. Move the type out of `internal/`, add an alias,
or unexport the identifier.

### Exported identifiers that no other package names

`ci/apisurface/own-package-only.txt` lists, as `<package path>.<name>`, the exported package-level
identifiers of public packages that no file of another package names, in any module of the
repository, test files included. Identifiers declared in `_test.go` files are not counted, and
the package's own tests, internal or external (`package p_test`), do not count as another
package.

The check fails when the list differs from the baseline:

- **A new entry.** You added an exported identifier that only its own package uses. Unexport
  it, or start the package under `internal/`. If it is API meant for callers outside the
  repository, run `make api-surface-baseline`, commit the baseline and say why in the PR: the
  baseline diff is where reviewers see the API grow.
- **A missing entry.** You removed or unexported an identifier, or another package now uses it.
  Run `make api-surface-baseline` to lock the reduction in, so that a later PR cannot take the
  slot back.

Limits:

- Only package-level identifiers count. Methods and struct fields are not checked: an interface
  elsewhere, reflection or an encoding can use them without naming them.
- An identifier counts as used only when another package *names* it. A type that callers only
  receive from a function, without naming it, is listed.

### No new public mock packages

`ci/apisurface/public-mocks.txt` lists the counterfeiter outputs that a `//go:generate`
directive writes into a public package, including a directive in a `_test.go` file. Outputs under `internal/` and into
`_test.go` files are not listed. The check fails on a new entry: generate new mocks into an
`internal/` package or a `_test.go` file (see [Mocking](mock.md)). It also fails on a missing
entry; run `make api-surface-baseline` to record that a mock package left the public API.

## Error sentinels

An exported `Err*` sentinel is API like any other identifier. Export a few *class* sentinels per
package and keep the per-check *detail* sentinels unexported. Build each detail with
`internal/errclass`, so that `errors.Is(err, <class>)` matches it and its message stays the
detail alone:

```go
var (
	// ErrInvalidIssue is the class of the errors returned when an issue action is malformed.
	ErrInvalidIssue = errors.New("invalid issue action")

	errNilOutput = errclass.New(ErrInvalidIssue, "nil output in issue action")
)
```

A class can be in another class (`issue.ErrInvalidIssueProof` is in `issue.ErrInvalidIssue`). At an
API boundary, `errclass.Mark(err, class)` puts an error that is not a sentinel, such as a decoding
error, in the class without changing its message. Tests in `package p_test` match a detail
through an `export_test.go` file that re-exports it. `errclass` imports only the standard library,
so the token API packages may use it.

See `token/core/zkatdlog/nogh/v1/issue/errors.go` for an example.

## New packages

A new package starts under `internal/` unless it is meant as API. Moving a package out of
`internal/` later is a compatible change; moving one in is a breaking change.

## Added exported identifiers on PRs

The `apidiff` PR job (`.github/workflows/apidiff.yml`) writes every compatible change, which
includes every added exported identifier, to the job summary. See
[API Compatibility Report](api-compatibility.md).
