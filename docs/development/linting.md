# Linting

golangci-lint is a highly efficient and widely used command-line tool for linting Go source code. 
It acts as a runner for multiple independent linters, executing them in parallel to speed up the analysis process. 
By aggregating the results from various linters, golangci-lint helps identify a broad range of potential issues, 
including code style violations, programming errors, complexity problems, and potential security vulnerabilities, 
contributing to cleaner and more maintainable Go projects.

To install the linter, follow the instruction here: [`https://golangci-lint.run/welcome/install/#local-installation`](https://golangci-lint.run/welcome/install/#local-installation).

To run the linter for the project, just run

```bash
make lint
```

To change the configuration of the linter, check the `.golangci.yml` (To be included soon).
This configuration is also used by our CI.

## Python

The Python scripts (`cmd/benchmarking`) are linted with [Ruff](https://docs.astral.sh/ruff/).
The configuration is in `ruff.toml`. The pinned version, with hashes, is in `ci/requirements-ruff.txt`.

```bash
pip install --require-hashes -r ci/requirements-ruff.txt
make ruff       # check
make ruff-fix   # apply the safe fixes
```

CI runs `make ruff` in the `python-lint` job of the `Tests` workflow.
To upgrade Ruff, edit `ci/requirements-ruff.in` and run
`uv pip compile requirements-ruff.in --generate-hashes -o requirements-ruff.txt` from `ci/`.
