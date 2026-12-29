# DevMachinesController

A queue and seats for heavy jobs on a few shared development machines.

> **Status: early.** The program works and is tested, but there is no release yet, and it has not served a group of
> machines. You can build it and try it on one computer. `dmc-agent install` puts the agent on a computer, and
> `dmc-agent uninstall` takes it away again.

## The problem

Several people, scripts and coding agents use the same two or three machines for builds, test stacks and long runs. Each
one sees a machine that looks free and starts. Together they fill the memory, and the system kills something.

## What it does

- **It knows the machines.** A small agent on each machine reports CPU, memory and what is already running. A virtual
  machine is counted inside its host, so WSL2 and the Windows PC around it are never promised twice.
- **It hands out seats.** A job names the most CPU and memory it will use, waits in one queue, and starts when it fits.
  A small job may go first when that does not delay the ones ahead of it. A job that has already run for hours, or a
  machine that stays closed, does not hold up the rest.
- **It never stops a job.** Nobody states a duration, and no running job is stopped or paused to make room for another.
  A seat is free again when the work is seen to have ended. What a job names is also the limit of each of its
  containers: `dmc` sets it on those that have none, with [a few exceptions](#an-example), so name the most the job
  will need.
- **It says why.** Every waiting job shows what has to end before it can start.
- **It stays small.** One program, `dmc`, is the command, the controller, the agent and the terminal screen. Its
  connections go over the SSH you already have. Nothing listens on the network until you start [the door](#the-door), which
  lets computers in that run `dmc-agent`, a program that is only an agent.

The controller is meant for Linux. Agents run on Linux and Windows, commands on both and inside WSL.

## An example

```
dmc run --project demo --name e2e-smoke --desc "Smoke test of the web shop" --cpus 8 --mem 6g -- ./ci/e2e.sh
```

`dmc run` waits for a seat, runs the command where you typed it, and gives the seat back when the command and the
containers of the job have ended: those with its label, those of the compose project `$DMC_PREFIX`, and those whose
fixed name was given with `--container` or `--compose-project`. It ends with the exit code of the command. The first and
the last line of the output are for scripts:

```
JOB=j142
...
DMC_RESULT id=j142 started=yes state=released exit=0 code=0 asked=8/6g
```

The command does not move to another machine by itself. With `--runner <name> --there` it runs on the machine of that
runner, over SSH; that machine needs `dmc-agent`, see [the door](#the-door). When the line breaks, the command goes on
there, and `dmc attach <id>` comes back to it. If nobody does, it is suspended after 30 minutes and ended a day later
(`dmc help run`).

Without `--there` it finds the machine it was given in `DMC_MACHINE` (an SSH alias, or `local`). In both cases its
limits are in `DMC_CPUS` and `DMC_MEM`, and the label for its containers is in `DMC_LABEL`:

```
docker run --label "$DMC_LABEL" --cpus "$DMC_CPUS" --memory "$DMC_MEM" --memory-swap "$DMC_MEM" ...
```

Without `--memory-swap`, Docker lets a container use as much swap again.

`dmc` leaves some containers without a limit: those that were there before the seat, and those that already use more than
it when `dmc` comes to set it. It also leaves out those that it knows only by a name from `--container` or
`--compose-project`, when that name does not begin with the project: in the project `demo` it limits `demo-db`, but not
`db`. Give those their limits yourself, as above.

Exit code 125 means that the command was not started; `code=` in the last line says why. A job that still waits when its
command goes away keeps its place for a while: `dmc run --ticket j142 -- ./ci/e2e.sh` goes on with it. `dmc --help` and
`dmc help run` have the rest.

## Try it on one computer

You need Go 1.25 or newer. Everything stays in the folder `dist`, which git ignores.

1. Build it:

   ```
   go build -o dist/ ./cmd/dmc
   ```

2. Write `dist/machines.toml`. This is for Linux:

   ```toml
   here = "my-pc"                    # the controller measures this computer itself

   [node.my-pc]
   kind    = "linux"
   reserve = { cpu = 2, ram = 4 }    # threads and GiB that jobs never get

   [runner.my-pc]
   node   = "my-pc"
   labels = ["linux"]
   ```

   On Windows write `kind = "windows"`, `reserve = { cpu = 2, ram = 4, commit = 4 }` and `labels = ["windows"]`. Inside
   WSL this does not work: WSL is measured from Windows.

3. Write `dist/client.toml`:

   ```toml
   machine = "my-pc"
   connect = ["dist/dmc", "gateway", "--socket", "dist/run/dmc.sock"]
   ```

4. Start the controller, and leave it running. Ctrl-C ends it. The whole path of the socket may have 100 bytes: in a deep
   folder name a shorter one, here and in `client.toml`.

   ```
   dist/dmc controller --config dist/machines.toml --dir dist/state --socket dist/run/dmc.sock
   ```

5. In a second terminal (in PowerShell the first line is `$env:DMC_CONFIG = "dist/client.toml"`):

   ```
   export DMC_CONFIG=dist/client.toml
   dist/dmc machines
   dist/dmc run --project demo --name hello --desc "A first try" --cpus 1 --mem 1g -- sleep 20
   ```

   On Windows add `--need windows`: without it a job asks for Linux. A machine takes its first job one minute after its
   first report.

6. In a third one, with the same `DMC_CONFIG`, look at it: `dist/dmc queue`, `dist/dmc job j1`, or `dist/dmc screen`.

[packaging](packaging/README.md) has example files for several machines: services, configurations and lines for SSH.

## Several machines

The controller runs on one machine. On each other one an agent runs and connects to it; the controller itself never
connects to anything. `dmc machines` says which agents are connected, where each machine is, and how long
the way to its agent and back takes. `Lost` means that nothing comes from that agent.

These lines in `machines.toml` are optional. A change of that file counts after a restart of the controller, which keeps
running jobs.

```toml
refresh_ms = 1000          # how often agents report and screens are refreshed, in milliseconds; at least 100,
                           # and less than half of stale and holder_lost in [times], so below 7500 with the usual 15 s

[node.linux-1]
id      = "m3"             # a short name: dmc pause m3 is the same as dmc pause linux-1
address = "192.0.2.13"     # shown to people; without it the first one that the agent reports is shown. A long
                           # IPv6 address is cut on the screen; dmc machines shows it whole where the terminal has room
```

### The door

`dmc door` lets computers of your own network in without an SSH account on the controller. It runs beside the controller
and listens on one port. Each computer there runs `dmc-agent`, which has a key of its own and may only report and wait to
be called.

`dmc agent add <name>`, typed on your computer, writes the file of the new machine, prints one line to paste there, and,
if the machine is to take jobs, opens it when a test has passed. `dmc agent remove <name>` forgets its key, cuts its
connections, and takes it out of the configuration when no job has a seat there; `dmc-agent uninstall` on that machine
removes the agent. The files that the door needs are in [packaging](packaging/README.md).

A machine that takes jobs needs an SSH server. On Windows `dmc-agent install` sets up one that only that computer itself
can reach. On Linux it uses the one of the system; where there is none, it asks before it installs one, and that one
listens on port 22 in every network of the computer.

The door is made for one network: do not open its port to the internet.

### A file for each machine

A machine can also have a file of its own, in the folder `machines.d` beside `machines.toml`:

```toml
# machines.d/linux-2.toml
[node.linux-2]
kind    = "linux"
reserve = { cpu = 2, ram = 2 }

[runner.linux-2]
node   = "linux-2"
labels = ["linux", "x64"]
ssh    = "linux-2"
```

- The controller reads `machines.toml` and then every file there whose name ends in `.toml`, in the order of their names,
  except those whose name begins with a dot.
  When two runners are equally good for a job, the one that was read first gets it.
- Such a file has one or more parts `[node.x]` and `[runner.x]`, and nothing else. They may name machines of the other files.
- A name or an ID that is there twice, or a file with a mistake, is an error that names the file, and the controller does
  not start.
- To take a machine away, delete its file and restart the controller; for one that came in through the door, use
  `dmc agent remove <name>` in place of that. While a job has a seat there, the controller does not
  start without that machine: it names the job. Put the file back until the job has ended.
  A job on any other machine that the files no longer have stops it too, so look at `dmc queue` before the restart.
- When a machine of that name comes back later, a pause is forgotten, and what `dmc allow` gave is not. To take that back, run
  `dmc allow <machine> --project <project> --until 2000-01-01` before you delete the file.

`dmc screen --refresh 250` refreshes one screen at another rate, and `+` and `-` change it while it runs. That changes
nothing for the queue. `refresh_ms` can: when one round of an agent takes longer than `refresh_ms`, its reports come
slower than that, and a seat whose work has ended is given back later, never earlier. The same holds for an agent of
version 0.1.0, which reports every 5 seconds: update the agents soon after the controller.

## On Windows

- **Scripts.** Windows cannot run `./ci/e2e.sh`. `dmc run` reads its first line (`#!`) and looks for that interpreter in
  the `PATH`, such as the `bash` of Git. It passes over the `bash.exe` of Windows, which leads into WSL.
- **`npm`, `mvn`, `gradlew`** are `.cmd` files, and `cmd.exe` has rules of its own for quotes. `dmc run` follows them. An
  argument that cannot be passed on as it is gets refused before the job asks for a seat.
- **Paths of another machine in Git Bash.** Git Bash changes an argument like `/srv/data` into a path of Windows before
  `dmc` sees it. Write `MSYS_NO_PATHCONV=1` before the command.
- **`-- bash ...` from PowerShell** runs the `bash` that the `PATH` names first. That may be the one of WSL.

What runs directly on Windows, or in WSL without Docker, is not measured job by job: it holds what it asked for until its
command ends. A job of `dmc run --there` on Windows itself is measured, one in WSL without Docker is not.

## What it is not

- **No security boundary.** It helps people who trust each other to share; see [SECURITY.md](SECURITY.md).
- **No cluster scheduler.** It does not copy your code to another machine, or run a job again after a restart.

## License

[Apache-2.0](LICENSE)
