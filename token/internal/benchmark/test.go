/*
Copyright IBM Corp. All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package benchmark

import (
	"context"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"runtime/trace"
	"strings"
	"testing"
	"time"

	math "github.com/IBM/mathlib"
	"github.com/stretchr/testify/require"
)

// GenerateCasesWithDefaults returns all combinations of TestCase created from the
// value of the flags: bits, curves, num_inputs, num_outputs, workers.
// The concrete defaults used are: bits=32, curves=math.BN254, num_inputs=2,
// num_outputs=2 and workers=runtime.NumCPU().
func GenerateCasesWithDefaults() ([]uint64, []math.CurveID, []TestCase, error) {
	bits, err := Bits(32)
	if err != nil {
		return nil, nil, nil, err
	}
	curves := Curves(math.BN254)
	inputs, err := NumInputs(2)
	if err != nil {
		return nil, nil, nil, err
	}
	outputs, err := NumOutputs(2)
	if err != nil {
		return nil, nil, nil, err
	}
	workers, err := Workers(runtime.NumCPU())
	if err != nil {
		return nil, nil, nil, err
	}

	return bits, curves, GenerateCases(bits, curves, inputs, outputs, workers), nil
}

// Test groups a set of benchmark TestCase values. The type is generic and can
// be used with any environment value produced by the provided newEnv
// constructor when running the benchmark functions on Test.
type Test[T any] struct {
	TestCases []TestCase
}

// NewTest constructs and returns a pointer to a Test initialized with the
// provided testCases.
func NewTest[T any](testCases []TestCase) *Test[T] {
	return &Test[T]{TestCases: testCases}
}

func sanitizeProfileName(name string) string {
	r := strings.NewReplacer("/", "_", "\\", "_", " ", "_", ":", "_")
	s := r.Replace(name)
	if s == "" {
		return "cpu"
	}

	return s
}

func startProfile(tb testing.TB) func() {
	tb.Helper()

	return startProfileInDir(tb, "./profile")
}

func startProfileInDir(tb testing.TB, dir string) func() {
	tb.Helper()
	require.NoError(tb, os.MkdirAll(dir, 0o750))
	prefix := sanitizeProfileName(tb.Name())

	cpuFile, err := os.Create(filepath.Join(dir, prefix+"_cpu.pprof"))
	require.NoError(tb, err)
	if err := pprof.StartCPUProfile(cpuFile); err != nil {
		_ = cpuFile.Close()
		require.NoError(tb, err)
	}

	traceFile, err := os.Create(filepath.Join(dir, prefix+"_trace.out"))
	if err != nil {
		pprof.StopCPUProfile()
		_ = cpuFile.Close()
		require.NoError(tb, err)
	}
	if err := trace.Start(traceFile); err != nil {
		_ = traceFile.Close()
		pprof.StopCPUProfile()
		_ = cpuFile.Close()
		require.NoError(tb, err)
	}

	prevMutexFraction := runtime.SetMutexProfileFraction(1)
	runtime.SetBlockProfileRate(1)

	return func() {
		defer func() {
			runtime.SetMutexProfileFraction(prevMutexFraction)
			runtime.SetBlockProfileRate(0)
		}()

		trace.Stop()
		_ = traceFile.Close()

		pprof.StopCPUProfile()
		_ = cpuFile.Close()

		runtime.GC()
		writeNamedProfile(tb, filepath.Join(dir, prefix+"_heap.pprof"), func(f *os.File) error {
			return pprof.WriteHeapProfile(f)
		})
		for _, kind := range []string{"mutex", "block", "goroutine"} {
			if p := pprof.Lookup(kind); p != nil {
				writeNamedProfile(tb, filepath.Join(dir, prefix+"_"+kind+".pprof"), func(f *os.File) error {
					return p.WriteTo(f, 0)
				})
			}
		}
	}
}

func writeNamedProfile(tb testing.TB, path string, write func(*os.File) error) {
	tb.Helper()
	f, err := os.Create(path) // #nosec G304
	require.NoError(tb, err)
	err = write(f)
	closeErr := f.Close()
	require.NoError(tb, err)
	require.NoError(tb, closeErr)
}

func prepareEnvs[T any](tb testing.TB, tc TestCase, newEnv func(*Case) (T, error)) []T {
	tb.Helper()
	n := SetupSamples()
	if n == 0 {
		n = 1
	}
	envs := make([]T, 0, n)
	for range n {
		e, err := newEnv(tc.BenchmarkCase)
		require.NoError(tb, err)
		envs = append(envs, e)
	}

	return envs
}

func pickEnv[T any](envs []T) T {
	if len(envs) == 1 {
		return envs[0]
	}

	return envs[rand.Intn(len(envs))]
}

// GoBenchmark runs the provided work function as standard go benchmarks using
// *testing.B. For each TestCase in the Test, it uses newEnv to create
// environment values of type T (1 by default, or SetupSamples() when > 0) and
// repeatedly invokes work on a chosen environment. If profiling is enabled, a
// profile is started and stopped around the benchmark. The function calls
// b.Helper() internally.
func (test *Test[T]) GoBenchmark(b *testing.B, newEnv func(*Case) (T, error), work func(ctx context.Context, env T) error) {
	b.Helper()
	if ProfileEnabled() {
		defer startProfile(b)()
	}

	for _, tc := range test.TestCases {
		b.Run(tc.Name, func(b *testing.B) {
			envs := prepareEnvs(b, tc, newEnv)

			for b.Loop() {
				require.NoError(b, work(b.Context(), pickEnv(envs)))
			}
		})
	}
}

func runParallelCase[T any](b *testing.B, tc TestCase, newEnv func(*Case) (T, error), work func(ctx context.Context, env T) error) {
	b.Helper()
	var (
		envs []T
		pool chan T
	)
	if n := SetupSamples(); n > 0 {
		envs = prepareEnvs(b, tc, newEnv)
	} else {
		procs := max(runtime.GOMAXPROCS(0), 1)
		pool = make(chan T, procs)
		for range procs {
			e, err := newEnv(tc.BenchmarkCase)
			require.NoError(b, err)
			pool <- e
		}
	}
	b.ResetTimer()

	b.RunParallel(func(pb *testing.PB) {
		var localEnv T
		if len(envs) == 0 {
			select {
			case localEnv = <-pool:
			default:
				var err error
				localEnv, err = newEnv(tc.BenchmarkCase)
				if err != nil {
					b.Error(err)

					return
				}
			}
		}

		for pb.Next() {
			env := localEnv
			if len(envs) > 0 {
				env = pickEnv(envs)
			}
			if err := work(b.Context(), env); err != nil {
				b.Error(err)

				return
			}
		}
	})
}

// GoBenchmarkParallel runs the provided work function in parallel using
// b.RunParallel. For each TestCase it runs a sub-benchmark, prepares
// environments via newEnv (one dedicated environment per parallel goroutine
// when SetupSamples() == 0, or a shared pool of SetupSamples() samples when
// > 0), resets the timer so setup cost is excluded, and executes work
// concurrently across goroutines managed by the testing package.
// Profiling is started if enabled. The method calls b.Helper().
func (test *Test[T]) GoBenchmarkParallel(b *testing.B, newEnv func(*Case) (T, error), work func(ctx context.Context, env T) error) {
	b.Helper()
	if ProfileEnabled() {
		defer startProfile(b)()
	}

	for _, tc := range test.TestCases {
		b.Run(tc.Name, func(b *testing.B) {
			runParallelCase(b, tc, newEnv, work)
		})
	}
}

// RunBenchmark runs the provided work function using the RunBenchmark harness
// (which returns a result that is printed). For each TestCase it prepares an
// environment constructor that either selects from prepared samples or creates
// a fresh environment per worker via newEnv. Profiling is started if enabled.
// The function calls t.Helper().
func (test *Test[T]) RunBenchmark(t *testing.T, newEnv func(*Case) (T, error), work func(ctx context.Context, env T) error) {
	t.Helper()
	if ProfileEnabled() {
		defer startProfile(t)()
	}

	for _, tc := range test.TestCases {
		t.Run(tc.Name, func(t *testing.T) {
			n := SetupSamples()
			envs := make([]T, 0, n)
			if n > 0 {
				for range n {
					e, err := newEnv(tc.BenchmarkCase)
					require.NoError(t, err)
					envs = append(envs, e)
				}
			}

			r, err := runBenchmark(
				NewConfig(
					tc.BenchmarkCase.Workers,
					Duration(),
					3*time.Second),
				defaultMonitorTick,
				func() (T, error) {
					if len(envs) > 0 {
						return pickEnv(envs), nil
					}

					return newEnv(tc.BenchmarkCase)
				},
				func(env T) error {
					return work(t.Context(), env)
				},
			)
			require.NoError(t, err)
			r.Print()
		})
	}
}
