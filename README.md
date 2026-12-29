# Bored-Manager-DMC

A queue and seats for heavy jobs on a few shared development machines.

> **Status: early.** It runs on four machines. The door, `dmc-agent` and `dmc run --there` have been used with one Windows
> laptop so far, for short jobs; with Linux behind the door only in tests. It is not integrated with Bored Manager yet.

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

To end such a job, type `dmc stop j142` on any of your computers, or Ctrl-C in its `dmc run` while that is connected. To
close the window of `dmc run` only breaks the line. The command has 10 seconds to clean up, then it is ended with
everything it has started, and the seat goes back. Containers go on, and keep the seat until they have ended: a script
that starts some has to stop them itself.

A command of `--there` starts in `$DMC_DIR`, a folder of the project that stays there between jobs. It is on one of the
drives which that machine has for jobs; `$DMC_DRIVE` is the name of the drive. The folder is empty at first: `dmc` does
not copy your code there, so the command has to bring it, for example through its stdin. The first drive with room is
taken, unless you ask for more:

```
dmc run --project shop --name build --desc "Build" --size m --runner win-1 --there --drive ssd --disk 50g -- go build ./...
```

`--drive` takes the name of a drive or its kind: `nvme`, `ssd` or `hdd`. `--disk` is the free space that the command needs.
`dmc` looks at the space once, before the start, and does not reserve it: two jobs can count on the same free space.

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
command goes away keeps its place for a while: `dmc run --ticket j142 -- ./ci/e2e.sh` goes on with it.

The other commands. Those for the owner are open to everyone who can log in to the account of the
controller; only a key that is restricted to a role cannot use them, see [What it is not](#what-it-is-not):

| Command | What it does |
|---|---|
| `dmc queue`, `dmc job <id>` | Shows what runs, what waits and why; all about one job |
| `dmc machines`, `dmc screen` | Shows the machines and what is free there; everything in the terminal, always up to date |
| `dmc mine --project <name>` | Lists the jobs of a project, with those that ended in the last 7 days |
| `dmc history` | Lists jobs that have ended, and what they used |
| `dmc probe` | Measures this computer; needs no controller |
| `dmc lease`, `dmc wait <id>` | Only asks for a seat, for a script that cannot be put into one command; goes on waiting for it |
| `dmc release <id>`, `dmc cancel <id>` | Gives a seat back; takes a waiting job out of the queue |
| `dmc pause <machine>`, `dmc resume <machine>` | For the owner: no new job there; end of that |
| `dmc allow <machine> --project <name> --until <day>` | For the owner: lets a project use a machine that is only for approved projects, until the end of that day |
| `dmc drop <id>` | For the owner: removes a job that is stuck from the list. It ends no program |

`dmc --help` and `dmc help <command>` have the rest.

## Install

| Computer | Needs |
|---|---|
| Yours, where you type commands and look at the screen | `dmc`, a `client.toml`, and SSH to the controller |
| The controller: one Linux machine that is always on | `dmc`, a `machines.toml`, and [a service](#the-controller) |
| Each machine that is measured or takes jobs, Linux or Windows | `dmc-agent`, which connects only through [the door](#the-door), or `dmc agent` over SSH: see [The agent](#the-agent). For jobs also [an SSH server](#the-door). WSL needs no agent: the one on Windows measures it |

Each line below takes the newest release from GitHub, compares the file with the SHA-256 in that release, and writes only
to folders of your account. It asks before it changes your `PATH` or updates an agent, and it stops nothing without that.
Do not use `sudo` or a window of the administrator.

### Linux and WSL

For x64 and arm64. It needs `curl`, and puts `dmc` into `~/.local/bin`:

```
curl -fsSL https://raw.githubusercontent.com/FireStarsSoft/Bored-Manager-DMC/main/install.sh | sh
```

The agent, on Linux and not in WSL:

```
curl -fsSL https://raw.githubusercontent.com/FireStarsSoft/Bored-Manager-DMC/main/install.sh | sh -s -- agent
```

### Windows

For x64, in PowerShell. It puts `dmc.exe` into `%USERPROFILE%\.local\bin`:

```
irm https://raw.githubusercontent.com/FireStarsSoft/Bored-Manager-DMC/main/install.ps1 | iex
```

The agent:

```
& ([scriptblock]::Create((irm https://raw.githubusercontent.com/FireStarsSoft/Bored-Manager-DMC/main/install.ps1))) agent
```

The files are not signed. Windows may warn of them, or a virus scanner may hold them back. Then compare them as below, or
build them yourself.

### The agent

`dmc-agent` connects only through [the door](#the-door) of the controller, so set that up first:
[packaging](packaging/README.md) has its files. Then `dmc agent add <name>`, typed on your computer, prints a line for the
new machine that installs `dmc-agent` and connects it in one go. You do not need the lines with `agent` above for that.

They are for when you want `dmc-agent` there before, and for Linux on arm64, for which the door has no file. They hand over
to `dmc-agent install`, which looks at the computer, names what is missing, and asks before it installs each part. At its
end it says how to type `connect`, which asks for the code: the word in the line of `dmc agent add` that begins with
`dmc-join-`. If the machine is to take jobs, type `install` and all that follows it in that line, in place of `connect`;
in the line for Windows, only up to the `}`.

Without a door, a machine is measured by `dmc` itself: `dmc agent` connects over SSH. It needs `dmc`, a `client.toml` with
a part `[agent]`, a key of its own, and on Linux the service `dmc-agent.service`. [packaging](packaging/README.md) has
examples for all of them. Use one of the two ways on a machine, not both.

### The controller

After the line for `dmc`, the first time:

```
mkdir -p ~/.config/dmc ~/.config/systemd/user
cd ~/.config/dmc
curl -fsSL -o machines.toml https://raw.githubusercontent.com/FireStarsSoft/Bored-Manager-DMC/main/packaging/machines.example.toml
curl -fsSL -o ~/.config/systemd/user/dmc-controller.service https://raw.githubusercontent.com/FireStarsSoft/Bored-Manager-DMC/main/packaging/dmc-controller.service
```

The machines in `machines.toml` are examples: delete them all, and write yours in their place. One that comes in through the
door needs no entry there, `dmc agent add` writes it a file of its own. For commands on the controller itself, write
`~/.config/dmc/client.toml`, with any name for this computer:

```toml
machine    = "lab-1"
controller = "local"
```

Then start it, and let it run while you are not logged in:

```
systemctl --user daemon-reload
systemctl --user enable --now dmc-controller
loginctl enable-linger
```

[packaging](packaging/README.md) has the other files: `client.toml` for your computer, the door, and the lines for SSH.

### Look at the script first

```
curl -fsSLO https://raw.githubusercontent.com/FireStarsSoft/Bored-Manager-DMC/main/install.sh
less install.sh
sh install.sh
```

In PowerShell:

```
irm https://raw.githubusercontent.com/FireStarsSoft/Bored-Manager-DMC/main/install.ps1 -OutFile install.ps1
notepad install.ps1
Get-Content -Raw install.ps1 | iex
```

Without a script: load the file for your system and `SHA256SUMS` from the
[releases](https://github.com/FireStarsSoft/Bored-Manager-DMC/releases), and compare. On Linux
`sha256sum --check --ignore-missing SHA256SUMS` does it. On Windows `(Get-FileHash dmc-windows-amd64.exe).Hash` has to be
the text in the line of that file, in capital letters. This finds a damaged file. It does not prove who has made it: both
come from the same place. Then put it in its place. On Linux:

```
mkdir -p ~/.local/bin
chmod +x dmc-linux-amd64
mv dmc-linux-amd64 ~/.local/bin/dmc
```

On Windows, give it the name `dmc.exe` in `%USERPROFILE%\.local\bin`. A `dmc-agent` puts itself in its place, with
`./dmc-agent-linux-amd64 install` after the same `chmod`, or `.\dmc-agent-windows-amd64.exe install`.

### Build it yourself

With Go 1.25 or newer:

```
git clone https://github.com/FireStarsSoft/Bored-Manager-DMC
cd Bored-Manager-DMC
go build -trimpath -o dist/ ./cmd/dmc ./cmd/dmc-agent
```

Put `dist/dmc` where the script would. `dist/dmc-agent install` puts the agent in its place by itself. These programs give
their version as `dev`; [`packaging/release.sh`](packaging/release.sh) makes the files of a release.

### Update and remove

The same line again updates. The controller first, and the agents soon after it. What runs with `dmc` goes on with the old
program until you restart it, for example with `systemctl --user restart dmc-controller`; that keeps running jobs. The agent
is updated and restarted after a question. For a certain release, write its version in the place of `agent`, or behind it:

```
curl -fsSL https://raw.githubusercontent.com/FireStarsSoft/Bored-Manager-DMC/main/install.sh | sh -s -- v0.3.0
```

With a door, put the two files of `dmc-agent` from the new release into its folder too
([packaging](packaging/README.md) names it): until then it gives new computers the old one.

To take the agent away, on Linux `~/.local/bin/dmc-agent uninstall`, and on Windows, in PowerShell:

```
& "$env:LOCALAPPDATA\dmc-agent\dmc-agent.exe" uninstall
```

For `dmc`, stop its services (`systemctl --user disable --now dmc-controller`, and `dmc-door` where there is one), then
delete the program. Delete `~/.config/dmc` and `~/.local/share/dmc` (on Windows `%AppData%\dmc`) too when you no longer want
its settings and the history of the jobs, and `~/.local/share/dmc-door`, which has the keys of the door. A line that was
added for the `PATH` stays; nothing else needs it.

## Try it on one computer

This tries a program that you have [built yourself](#build-it-yourself). With an installed one, leave out step 1, make the
folder `dist`, and write `dmc` in the place of `dist/dmc`. Everything stays in that folder, which git ignores.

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
if the machine is to take jobs, opens it when a test has passed. If you choose so in its menus, it also makes a key only
for dmc, `~/.ssh/dmc_ed25519`, and adds the entry for the machine to `~/.ssh/config` on your computer; the file from before
is kept beside it. `dmc agent remove <name>` forgets its key, cuts its connections, and takes it out of the configuration
when no job has a seat there; `dmc-agent uninstall` on that machine removes the agent. The files that the door needs are in
[packaging](packaging/README.md).

A machine that takes jobs needs an SSH server. On Windows `dmc-agent install` sets up one that only that computer itself
can reach. On Linux it uses the one of the system; where there is none, it asks before it installs one, and that one
listens on port 22 in every network of the computer.

`dmc speedtest <name>` measures the way between the door and a machine behind it, in some 20 seconds: the speed in each
direction and the round trip.

- It is the way from the controller, not from the computer where you type.
- It is the speed of one encrypted TCP connection. Of each direction the first 2 seconds are left out and the next 6
  are counted, with at most 1 GB sent.
- It takes speed from a job over there, and a job from it. So it refuses while a job has a seat there; `--force` measures
  all the same.
- The door rests for a minute after each test, and `speed_gb_per_day` in `agent.toml` on that machine limits a day: 10 when
  it is not given, both directions together, and 0 allows none. `--force` does not change these two.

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

[Apache-2.0](LICENSE). The programs also contain work of others: [THIRD_PARTY_LICENSES](THIRD_PARTY_LICENSES) has its licences.
