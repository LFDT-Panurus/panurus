# API Compatibility Report

The API report lists the exported API changes of each Go module between two git refs.
It uses [`apidiff`](https://pkg.go.dev/golang.org/x/exp/cmd/apidiff).

```bash
make install-tools            # installs apidiff from tools/
make api-report BASE=v0.28.0  # any git ref; FORMAT=md|json, MODULES=..., TAGS=...
```

[Release Scripts and Workflows, section 3](release-scripts.md#3-api-reportsh) specifies `ci/scripts/api-report.sh`, its filters and blind spots, and the `apidiff` PR job of `.github/workflows/apidiff.yml`.
[Gates](release-process.md#92-gates) gives the policy.
[API Surface Checks](api-surface.md) keeps the exported surface from growing unnoticed.
