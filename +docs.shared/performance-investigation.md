# Performance Investigation

Use this guide when investigating slowness or resource growth, benchmarking, making or checking a performance claim, or accepting complexity in exchange for speed. It extends `code-performance.md`.

Measurement is required here. Never report an unmeasured gain as fact; describe it as expected.

## Investigation

1. State the metric, workload, current value and target. Establish what changed.
2. Reproduce the problem with representative data, concurrency, configuration and runtime version, or use existing production metrics, traces and profiles. Record a baseline.
3. Classify where time goes. High CPU calls for a CPU profile. High latency with low CPU means waiting on I/O, locks, pools or queues, so use tracing or wall-clock profiling.
4. Find the largest contributor and estimate the most that fixing it could save.
5. Change one thing. Prefer removing work, then a better algorithm, fewer round trips, less allocation, overlapping independent work and, last, low-level tuning.
6. Measure again under the same conditions and confirm behaviour is unchanged. Revert complexity that brings no meaningful gain, and stop at the target.

Do not change settings at random or treat the first anomaly as the cause without evidence. Obtain authorisation before profiling or load testing production.

## Benchmarks

- Use realistic sizes, distributions, hit rates and contention. Confirm what limits the benchmark so that it measures the intended operation.
- Use an established harness such as JMH for microbenchmarks. Account for warm-up, dead-code elimination, caching and garbage collection.
- Compare the baseline and candidate in the same optimised environment, repeat runs and report the spread. Use percentiles for latency. Treat differences within the noise as no difference.
- Confirm a microbenchmark gain at system level before accepting significant complexity for it.
- Report the environment, workload, before and after values, and remaining trade-offs.
