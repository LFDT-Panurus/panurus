/*
Copyright IBM Corp All Rights Reserved.

SPDX-License-Identifier: Apache-2.0
*/

package fscbench

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/benchmark/stats"

	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/errors"
	"github.com/hyperledger-labs/fabric-smart-client/pkg/utils/proto"
	viewregistry "github.com/hyperledger-labs/fabric-smart-client/platform/view/services/view"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/services/view/grpc/server/protos"
	"github.com/hyperledger-labs/fabric-smart-client/platform/view/view"
)

// histogramOptions are the latency histogram buckets of the remote benchmark.
var histogramOptions = stats.HistogramOptions{NumBuckets: 2495, GrowthFactor: .01}

// NamedFactory registers Factory under Name.
type NamedFactory struct {
	Name    string
	Factory viewregistry.Factory
}

// Workload is a named view factory with optional parameters.
type Workload struct {
	Name    string
	Factory viewregistry.Factory
	Params  any
}

// viewManager is satisfied by the value returned from viewregistry.GetManager.
type viewManager interface {
	NewView(id string, in []byte) (view.View, error)
	InitiateView(ctx context.Context, view view.View) (any, error)
}

// ReportTPS reports transactions per second.
func ReportTPS(b *testing.B) {
	b.Helper()
	b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "TPS")
}

func marshalParams(params any) ([]byte, error) {
	if params == nil {
		return nil, nil
	}

	return json.Marshal(params)
}

// createClients creates numConn clients and a function that closes them.
func createClients(numConn int, confPath string) ([]*ViewClient, func(), error) {
	ccs := make([]*ViewClient, 0, numConn)
	closers := make([]func(), 0, numConn)
	closeAll := func() {
		for _, c := range closers {
			c()
		}
	}
	for range numConn {
		cc, closer, err := SetupClient(confPath)
		if err != nil {
			closeAll()

			return nil, nil, err
		}
		ccs = append(ccs, cc)
		closers = append(closers, closer)
	}

	return ccs, closeAll, nil
}

// makeCaller returns a function that signs and sends a new CallView command on
// every call, as the server accepts each signed command only once.
func makeCaller(cli *ViewClient, fid string, input []byte) func(ctx context.Context) error {
	return func(ctx context.Context) error {
		sc, err := cli.CreateSignedCommand(&protos.Command{
			Payload: &protos.Command_CallView{CallView: &protos.CallView{Fid: fid, Input: input}},
		})
		if err != nil {
			return err
		}
		resp, err := cli.Client.ProcessCommand(ctx, sc)
		if err != nil {
			return err
		}
		commandResp := &protos.CommandResponse{}
		if err := proto.Unmarshal(resp.Response, commandResp); err != nil {
			return err
		}
		if commandResp.GetErr() != nil {
			return errors.Errorf("error from view during process command: %s", commandResp.GetErr().GetMessage())
		}

		return nil
	}
}

// roundRobin returns a picker cycling over callers.
func roundRobin(ccs []*ViewClient, fid string, in []byte) func() func(ctx context.Context) error {
	callers := make([]func(ctx context.Context) error, len(ccs))
	for i, cc := range ccs {
		callers[i] = makeCaller(cc, fid, in)
	}
	var rr atomic.Uint64

	return func() func(ctx context.Context) error {
		return callers[rr.Add(1)%uint64(len(callers))]
	}
}

// RunAPIBenchmark benchmarks the View API of vm directly, with a reused view
// (f=0) and with a new view per call (f=1).
func RunAPIBenchmark(b *testing.B, vm viewManager, wl Workload) {
	b.Helper()
	in, err := marshalParams(wl.Params)
	require.NoError(b, err)

	// warmup
	f, err := vm.NewView(wl.Name, in)
	require.NoError(b, err)
	for range 1000 {
		_, err = vm.InitiateView(context.Background(), f)
		require.NoError(b, err)
	}
	runtime.GC()
	b.ResetTimer()

	b.Run(fmt.Sprintf("w=%s/f=0/nc=0", wl.Name), func(b *testing.B) {
		b.RunParallel(func(pb *testing.PB) {
			f, err := vm.NewView(wl.Name, in)
			require.NoError(b, err)
			for pb.Next() {
				_, err = vm.InitiateView(context.Background(), f)
				require.NoError(b, err)
			}
		})
		ReportTPS(b)
	})

	b.Run(fmt.Sprintf("w=%s/f=1/nc=0", wl.Name), func(b *testing.B) {
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				f, err := vm.NewView(wl.Name, in)
				require.NoError(b, err)
				_, err = vm.InitiateView(context.Background(), f)
				require.NoError(b, err)
			}
		})
		ReportTPS(b)
	})
}

// RunAPIGRPCBenchmark benchmarks the View API over gRPC for each connection count.
func RunAPIGRPCBenchmark(b *testing.B, wl Workload, clientConfPath string, connCounts []int) {
	b.Helper()
	in, err := marshalParams(wl.Params)
	require.NoError(b, err)

	for _, nc := range connCounts {
		ccs, cleanup, err := createClients(nc, clientConfPath)
		require.NoError(b, err)
		require.NoError(b, warmup(ccs, wl.Name, in))

		runtime.GC()
		b.ResetTimer()

		b.Run(fmt.Sprintf("w=%s/f=1/nc=%d", wl.Name, nc), func(b *testing.B) {
			pick := roundRobin(ccs, wl.Name, in)
			b.RunParallel(func(pb *testing.PB) {
				for pb.Next() {
					if err := pick()(b.Context()); err != nil {
						b.Errorf("err %v", err)
					}
				}
			})
			ReportTPS(b)
		})

		cleanup()
	}
}

// warmup drives every client concurrently until warm.
func warmup(ccs []*ViewClient, fid string, in []byte) error {
	var wg sync.WaitGroup
	errs := make(chan error, len(ccs)*runtime.NumCPU())
	for _, cc := range ccs {
		caller := makeCaller(cc, fid, in)
		for range runtime.NumCPU() {
			wg.Go(func() {
				for range 100 {
					if err := caller(context.Background()); err != nil {
						errs <- err

						return
					}
				}
			})
		}
	}
	wg.Wait()
	close(errs)

	return <-errs
}

// RemoteBenchmarkConfig holds the parameters of a remote benchmark suite.
type RemoteBenchmarkConfig struct {
	Workloads      []Workload
	ClientConfPath string
	ConnCounts     []int // number of gRPC connections to test
	WorkerCounts   []int // number of concurrent workers to test
	WarmupDur      time.Duration
	BenchTime      time.Duration
	Count          int    // number of executions per configuration
	BenchName      string // prefix for output lines
}

// RunRemoteBenchmarkSuite runs workloads × connection counts × worker counts × count
// against a remote node, printing results in Go benchmark format.
// It runs outside `go test`, so it panics on errors.
func RunRemoteBenchmarkSuite(cfg RemoteBenchmarkConfig) {
	for _, wl := range cfg.Workloads {
		in, err := marshalParams(wl.Params)
		if err != nil {
			panic(fmt.Sprintf("failed to marshal workload params: %v", err))
		}

		for _, nc := range cfg.ConnCounts {
			ccs, cleanup, err := createClients(nc, cfg.ClientConfPath)
			if err != nil {
				panic(fmt.Sprintf("failed to create clients: %v", err))
			}
			if err := warmup(ccs, wl.Name, in); err != nil {
				panic(fmt.Sprintf("warmup failed: %v", err))
			}
			runtime.GC()

			fmt.Printf("%s/w=%v/nc=%d\n", cfg.BenchName, wl.Name, nc)
			for _, nw := range cfg.WorkerCounts {
				for range cfg.Count {
					fmt.Printf("%s/w=%v/nc=%d-%v\t\t ", cfg.BenchName, wl.Name, nc, nw)

					warmDeadline := time.Now().Add(cfg.WarmupDur)
					hist, failed := runDeadline(roundRobin(ccs, wl.Name, in), nw, warmDeadline, warmDeadline.Add(cfg.BenchTime))
					if hist.Count == 0 {
						panic(fmt.Sprintf("no successful call (%d failed)", failed))
					}
					if failed > 0 {
						fmt.Fprintf(os.Stderr, "warning: %d calls failed\n", failed)
					}
					printHistogram(hist, cfg.BenchTime)
				}
			}

			cleanup()
		}
	}
}

// runDeadline runs numWorker workers until endDeadline and returns the merged
// latency histogram of the calls that started after warmDeadline, and the
// number of failed calls.
func runDeadline(pick func() func(ctx context.Context) error, numWorker int, warmDeadline, endDeadline time.Time) (*stats.Histogram, uint64) {
	ctx, cancel := context.WithDeadline(context.Background(), endDeadline)
	defer cancel()

	hists := make([]*stats.Histogram, numWorker)
	var failed atomic.Uint64
	var wg sync.WaitGroup
	for slot := range numWorker {
		wg.Go(func() {
			hist := stats.NewHistogram(histogramOptions)
			for ctx.Err() == nil {
				start := time.Now()
				err := pick()(ctx)
				switch {
				case err != nil && ctx.Err() == nil:
					failed.Add(1)
				case err == nil && start.After(warmDeadline):
					_ = hist.Add(time.Since(start).Nanoseconds())
				}
			}
			hists[slot] = hist
		})
	}
	wg.Wait()

	merged := stats.NewHistogram(histogramOptions)
	for _, h := range hists {
		merged.Merge(h)
	}

	return merged, failed.Load()
}

// printHistogram prints TPS and latency percentiles in testing.BenchmarkResult format.
func printHistogram(hist *stats.Histogram, duration time.Duration) {
	r := testing.BenchmarkResult{N: int(hist.Count), T: duration, Extra: map[string]float64{
		"TPS":         float64(hist.Count) / duration.Seconds(),
		"ns/op (p5)":  float64(percentile(.5, hist)),
		"ns/op (p95)": float64(percentile(.95, hist)),
		"ns/op (p99)": float64(percentile(.99, hist)),
		"ns/op":       0,
	}}
	fmt.Println(r.String())
}

// percentile computes the p-th percentile (0.0–1.0) of a histogram.
func percentile(p float64, h *stats.Histogram) int64 {
	need := int64(float64(h.Count) * p)
	have := int64(0)
	for _, bucket := range h.Buckets {
		if have+bucket.Count >= need {
			percent := float64(need-have) / float64(bucket.Count)

			return int64((1.0-percent)*bucket.LowBound + percent*bucket.LowBound*(1.0+histogramOptions.GrowthFactor))
		}
		have += bucket.Count
	}
	panic("should have found a bound")
}
