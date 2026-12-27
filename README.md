# DevMachinesController

A queue and seats for heavy jobs on a few shared development machines.

> **Status: early.** The rules of the queue are written and tested as a Go package (`internal/sched`). There is no program to
> install yet; the examples show what is being built.

## The problem

Several people, scripts and coding agents use the same two or three machines for builds, test stacks and long runs. Each
one sees a machine that looks free and starts. Together they fill the memory, and the system kills something.

## What it will do

- **Know the machines.** A small agent on each machine reports CPU, memory and what is already running. A virtual
  machine is counted inside its host, so WSL2 and the Windows PC around it are never promised twice.
- **Hand out seats.** A job names the most CPU and memory it will use, waits in one queue, and starts when it fits.
  A small job may go first when that does not delay the ones ahead of it. A job that has already run for hours, or a
  machine that stays closed, does not hold up the rest.
- **Never stop a job.** Nobody states a duration, and no running job is stopped or paused to make room for another.
  A seat is free again when the work is seen to have ended. What a job names is also its limit: `dmc` sets it on the
  job's containers when they have none, so name the most the job will need.
- **Say why.** Every waiting job shows what has to end before it can start.
- **Stay small.** One program, `dmc`, is the command, the controller, the agent and the terminal screen. Every
  connection goes out over the SSH you already have; no new port is opened.

## An example

```
dmc run --project demo --name e2e-smoke --desc "Smoke test of the web shop" --cpus 8 --mem 6g -- ./ci/e2e.sh
```

`dmc run` waits for a seat, runs the command where you typed it, and gives the seat back when the command and the
containers it started have ended. The command finds the machine it was given in `DMC_MACHINE` and its limits in
`DMC_CPUS` and `DMC_MEM`.

## What it is not

- **No security boundary.** It helps people who trust each other to share; see [SECURITY.md](SECURITY.md).
- **No cluster scheduler.** It does not copy your code, start a job on another machine for you, or run it again
  after a restart.

## License

[Apache-2.0](LICENSE)
