# Windows desktop process counter

This passive sampler measures two existing Windows process trees on the same clock. It never launches, foregrounds or closes either application. It reads Windows process metadata, memory counters and CPU times. JSON contains aggregate readings and counts by executable basename. The process IDs, parent IDs, creation times, absolute timestamps and paths stay out of the report. The program never requests command lines or reads application data.

[Sampler source](counter.cpp) · [Offline tests](test.cpp) · [Earlier desktop measurements](../README.md#earlier-windows-benchmarks)

## Build and run

Use an x64 MSVC developer shell with a recent Windows SDK that includes `PROCESS_MEMORY_COUNTERS_EX2`. The offline test checks CPU arithmetic, PID reuse, membership changes and snapshot consistency.

~~~powershell
cl.exe /nologo /std:c++17 /W4 /WX /EHsc /MT /utf-8 /O2 counter.cpp /link /out:counter.exe
cl.exe /nologo /std:c++17 /W4 /WX /EHsc /MT /utf-8 /O2 test.cpp /link /out:test.exe
.\test.exe
~~~

Supply each application's stable main process ID and executable basename. Use a new output filename for each run. For example, with the correct numeric IDs in `$harmonyRoot` and `$discordRoot`, the following gives 61 observations and 60 CPU intervals.

~~~powershell
.\counter.exe $harmonyRoot Harmony.exe $discordRoot Discord.exe --seconds 60 --out pass.json
~~~

Use `--samples N` in place of `--seconds N` for exactly N observations including tick zero. The interval defaults to 1,000 milliseconds. An optional `--interval-ms N` accepts 100 through 60,000. The duration must be an integer multiple of the interval and at most 24 hours.

Exit code 0 means the full sample set passed the consistency checks. Exit code 1 indicates invalid arguments or an output error. Exit code 2 indicates a flagged measurement. Require both `complete` and `valid` to be true before reporting results. The program stops early on a lost or replaced root, overlapping roots or failed process enumeration.

## Check the one-minute example

Open the new `pass.json` in PowerShell. With the default interval, the first observation supplies a baseline and the next 60 supply CPU intervals.

~~~powershell
$run = Get-Content -LiteralPath .\pass.json -Raw | ConvertFrom-Json
$run | Select-Object complete, valid, requestedSamples, intervalMs, logicalProcessors
if (-not $run.complete -or -not $run.valid -or $run.samples.Count -ne 61) {
    throw 'Check the run before using these measurements.'
}
~~~

Record the app versions, call participants and capture settings alongside the file. For Harmony, include both the server version and the Windows build. The [0.3 comparison method](https://yandleyick.com/harmony/desktop-comparison.json) explains which sessions used a local viewer.

## Audit the readings

- Each tick takes two Windows Tool Help process lists around the paired reads. Starting at each named root, the sampler follows parent links recursively, includes helpers regardless of image name and rejects children older than their parent. It checks PID plus process creation time and compares membership across ticks. A missing, ambiguous or changed process, failed read, regressing CPU counter, unmeasured descendant or timing overrun flags the run. A timing overrun means lateness or sample cost exceeding 20% of the interval.
- Each app's `elapsedMs` uses the midpoint of its readings relative to its first midpoint. Tick timing uses the midpoint of both lists and readings. The two apps share a schedule and are queried consecutively. The timing includes their actual sampling jitter.
- `privateWorkingSetBytes` counts private resident memory. `privateBytes` counts private committed memory, including memory outside the working set. `workingSetBytes` sums resident pages and can double-count shared pages. Divide bytes by 1,048,576 for MiB. [Windows memory counters](https://learn.microsoft.com/en-us/windows/win32/api/psapi/ns-psapi-process_memory_counters_ex2)
- `cpu100ns` sums cumulative kernel and user time for the current tree. Tick zero has no preceding interval. Later `cpuHostPct` values equal `100 × cpuDelta100ns ÷ 10000 ÷ intervalMs ÷ logicalProcessors`. An interval touching a flagged sample has a null CPU delta and percentage. For the entire clean run, use the difference between final and first CPU totals and the app's final elapsed time. A displayed zero can reflect Windows CPU-time accounting resolution. [Windows process times](https://learn.microsoft.com/en-us/windows/win32/api/processthreadsapi/nf-processthreadsapi-getprocesstimes)
- These counters can miss helpers that run entirely between snapshots or were already detached from the root. They cannot establish sign-in status, window visibility or equivalent workloads. A clean result describes the observed processes and conditions only.
