# Generation Mock Files

We use `counterfeiter` to generate mocks. 

For example, `internal/mock` contains mock auto-generated files for the Driver API (`token/driver`).
The generation directives can be found close to the interface that needs to be mocked, for example at `token/driver/transfer.go`:
```
//go:generate counterfeiter -o ../../internal/mock/ts.go -fake-name TransferService . TransferService
```
To regenerate all mock files, go to `token/driver` and run `go generate`.
The same applies to other packages containing the `//go:generate` directive.

The counterfeiter version is pinned in `tools/go.mod`; `make install-tools` installs it.
Regenerate with that version so fakes don't drift.

## Where Fakes Live

Fakes are test-only code and should not be part of the public API:

- A fake used by one package only goes into a `_test.go` file of that package.
- A fake shared by several packages or modules goes under the root
  `internal/mock/<original path>`. Every module in this repository can import it,
  because their module paths are under the repository root.

For example, `token/services/identity/idemixnym/km.go` generates both kinds:
```
//go:generate counterfeiter -o ../../../../internal/mock/token/services/identity/idemixnym/mock/identity_store_service.go -fake-name IdentityStoreService . IdentityStoreService
//go:generate counterfeiter -o identity_store_service_fake_test.go -fake-name FakeIdentityStoreService . IdentityStoreService
```
The shared fake ends with `var _ idemixnym.IdentityStoreService = ...`, which imports
`idemixnym`. Tests in `package idemixnym` cannot import it without an import cycle,
so they use the in-package `FakeIdentityStoreService` instead.

### Test-only fakes in the external test package

If the single consumer is the package's external test package, use `-test`
(counterfeiter v6.13.0 or later) with an output path ending in `_test.go`:
```
//go:generate counterfeiter -test -o fake_ts_test.go -fake-name TransferService . TransferService
```
The fake is written as `package <pkg>_test`, so only the external tests of that
package (files declaring `package <pkg>_test`) can use it.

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
