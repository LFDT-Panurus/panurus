# Generation Mock Files

We use `counterfeiter` to generate mocks.

The generation directives sit close to the interface that is mocked, or in the test file
that uses the fake. To regenerate the fakes of a package, go to its directory and run
`go generate`. The same applies to every package that has a `//go:generate` directive.

The counterfeiter version is pinned in `tools/go.mod`; `make install-tools` installs it.
Regenerate with that version so fakes don't drift.

## Where a Fake Goes

A fake is part of the module API only if it is in a non-test file. Put it in the smallest
scope that its users need.

When updating tests after moving fakes, replace old mock imports with their current
`internal/` location. Fakes in another package's `_test.go` files cannot be imported;
use a local fake in the consuming test package instead.

### Fakes Used by One Package's Tests

When only the tests of one package use a fake, generate it into a `_test.go` file of that
package. Do not create a `mock` package for it.

- Tests in `package x_test` (external): use `-test` (counterfeiter v6.13.0 or later). The fake
  is generated into `x_test`, so only the external tests of `x` can use it.
  ```
  //go:generate counterfeiter -test -o fake_query_service_test.go -fake-name QueryService . QueryService
  ```
- Tests in `package x` (internal): use a plain `-o` with a `_test.go` name. Pick a fake name
  that does not clash with a name in `x`. The `Fake` prefix is the usual choice.
  ```
  //go:generate counterfeiter -o fake_verifier_des_test.go -fake-name FakeVerifierDES . VerifierDES
  ```
- The interface is unexported and the tests are in `package x_test`: `-test` refuses
  unexported targets. Generate the fake into `package x` with a plain `-o` and a `Fake`
  name, and refer to it from the external tests as `x.FakeName`.
  ```
  //go:generate counterfeiter -o fake_vault_test.go -fake-name FakeVault . vault
  ```
- The interface is in another package: put the directive in the consumer package, for
  example at the top of the test file that uses the fake, and give the full import path.
  ```
  //go:generate counterfeiter -test -o fake_service_test.go -fake-name AuditService github.com/LFDT-Panurus/panurus/internal/token/services/ttx/dep/auditor.Service
  ```

Name the generated files `fake_<name>_test.go`.

### Fakes Shared by Several Packages

When the tests of more than one package or module use a fake, generate it under the root
`internal/mock/<original path>`. Every module in this repository can import it, because
their module paths are under the repository root, and it stays out of the public API.

For example, `token/services/identity/idemixnym/km.go` generates both kinds:
```
//go:generate counterfeiter -o ../../../../internal/mock/token/services/identity/idemixnym/mock/identity_store_service.go -fake-name IdentityStoreService . IdentityStoreService
//go:generate counterfeiter -o identity_store_service_fake_test.go -fake-name FakeIdentityStoreService . IdentityStoreService
```
The shared fake ends with `var _ idemixnym.IdentityStoreService = ...`, which imports
`idemixnym`. Tests in `package idemixnym` cannot import it without an import cycle,
so they use the in-package `FakeIdentityStoreService` instead.

### Public `mock` Packages
Do not generate new mocks into a public `mock` package: a fake in a public package is
exported API. `make api-surface-check` fails on a new counterfeiter output in a public
package; see [API Surface Checks](api-surface.md).

### Test-only fakes in the external test package

A fake in a non-test file of a `mock` package next to the interface is public. Every
exported name in it is part of the module API, and each regeneration can change it.
Do not add new ones unless the fakes are meant for users of the module. The Driver API
fakes, for example, moved from `token/driver/mock` to `internal/mock` for this reason
(see [Fakes of the Driver API for driver authors](#fakes-of-the-driver-api-for-driver-authors)).

## Argument copies

Fakes record a copy of every slice argument, including named slice types such as
`driver.Identity`. Mutating a slice after the call does not change what `XxxArgsForCall`
returns, and the recorded slice is not the same backing array the caller passed.

## Fakes of the Driver API for driver authors

The `token/driver` fakes live under `internal/`, so they are not part of the public API
and only Panurus code can import them. They used to be the public package `token/driver/mock`.
A driver written outside this repository generates its own fakes from `token/driver`, in its
own module, for example:

```go
//go:generate counterfeiter -o mock/ts.go -fake-name TransferService github.com/LFDT-Panurus/panurus/token/driver.TransferService
```

The fakes then follow the `token/driver` version the driver pins, and a Panurus upgrade
does not break the driver's tests through a change to a generated file.
