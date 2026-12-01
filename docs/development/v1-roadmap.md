# Versioning towards v1.0

This page describes how Panurus plans to reach a v1 module. The [Release Process](release-process.md) covers how each version ships.

## 1. Why the root module stays v0

A `v1.0.0` tag freezes every exported name of every package in the module, until a new `/v2` module path. Minors may still add names and deprecate them. A stable module should not depend on an unstable one. FSC is v0, and Panurus exposes FSC types widely. So the root module stays v0 while FSC is v0.

## 2. The path to v1

The path to v1 is a core module with a written stability promise. The maintainers decide its scope when FSC reaches v1. gorelease returns as a release gate with that module.

Lockstep tagging ([Tags](release-process.md#33-tags)) applies to v0. The maintainers decide the v1 module layout together with the core module. Before v1, they also:

- set the support window of the last 0.x line;
- add a note to the v1 upgrade guide and the release notes: v0 and v1 share one module path, so `go get -u` moves v0 users to v1;
- make the API check on `main` block incompatible changes ([Gates](release-process.md#92-gates)).
