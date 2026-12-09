# Generation Mock Files

We use `counterfeiter` to generate mocks. 

For example, `token/driver/mock` contains mock auto-generated files for the Driver API..
The generation directives can be found close to the interface that needs to be mocked, for example at `token/driver/transfer.go`:
```
//go:generate counterfeiter -o mock/ts.go -fake-name TransferService . TransferService
```
To regenerate all mock files, go to `token/driver` and run `go generate`.
The same applies to other packages containing the `//go:generate` directive. 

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
