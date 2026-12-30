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
  lets computers in that run `dmc-agent`, a program that is only an agent, or [direct connections](#faster-ways-for-the-data-of-a-job)
  on such a computer.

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

On Linux, `dmc` does not see a container that was started with a `cgroup_parent` of its own (`--cgroup-parent` of
`docker run`). Such a container gets no limit, what it uses is not shown as that of its job, and the seat does not wait
for its end. Leave that setting out for the containers of a job.

Exit code 125 means that the command was not started; `code=` in the last line says why. A job that still waits when its
command goes away keeps its place for a while: `dmc run --ticket j142 -- ./ci/e2e.sh` goes on with it.

The other commands. Those for the owner are open to everyone who can log in to the account of the
controller; only a key that is restricted to a role cannot use them, see [What it is not](#what-it-is-not):

| Command | What it does |
|---|---|
| `dmc queue`, `dmc job <id>` | Shows what runs, what waits and why; all about one job |
| `dmc machines`, `dmc screen` | Shows the machines and what is free there; everything in the terminal, always up to date: see [The screen](#the-screen) |
| `dmc mine --project <name>` | Lists the jobs of a project, with those that ended in the last 7 days |
| `dmc history` | Lists jobs that have ended, and what they used |
| `dmc probe` | Measures this computer; needs no controller |
| `dmc test [machine]` | Sends a small job to a machine, or to all of them: see [Test a machine](#test-a-machine) |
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

It also makes a link `devmachinescontroller` beside it, a second name of the same program. Typed alone in a terminal, that
name opens the screen, as `dmc screen` does. In a script it prints the short help, and with words behind it, such as
`devmachinescontroller queue`, it does what `dmc` does with them.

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

From 0.4.0 on an agent can also change to a newer version by itself, once somebody has said yes. It tries whether the new
program runs, waits until no job runs and nobody works there over SSH, and lets no new job come while it changes. A new
version that gets no connection within a few minutes goes away again, and the one before comes back. `dmc-agent status` says
how it stands, and `dmc-agent update cancel` takes the yes back. A yes counts for one file, for 24 hours, and until the agent
starts again. There are three ways for the new program to get there:

- **From the door.** Put the two files of `dmc-agent` from the new release into its folder
  ([packaging](packaging/README.md) names it) just before you restart the controller; until then new computers get the old
  one from there too. The controller then tells each older `dmc-agent` that the door has a newer one, and the computer there
  shows it in the menu of [its icon](#the-icon) and in `dmc-agent status`. Nothing is loaded before somebody at that computer says yes, in
  that menu or with `dmc-agent update`. When you put the versions of before back, a yes that still waits ends within some
  minutes.
- **From your computer,** with `dmc agent update <name>`, for a machine that takes jobs: see [The door](#the-door).
- **By hand.** Put it beside the one that is installed, as `~/.local/bin/dmc-agent.new` on Linux and as `dmc-agent.new.exe` in
  `%LocalAppData%\dmc-agent` on Windows, and say yes to it there with `dmc-agent update`.

This changes the program only. When `dmc-agent status` then names something that the new version would set up in another way,
`dmc-agent install` puts it right.

To take the agent away, on Linux `~/.local/bin/dmc-agent uninstall`, and on Windows, in PowerShell:

```
& "$env:LOCALAPPDATA\dmc-agent\dmc-agent.exe" uninstall
```

For `dmc`, stop its services (`systemctl --user disable --now dmc-controller`, and `dmc-door` where there is one), then
delete the program, and the link `devmachinescontroller` beside it where there is one. Delete `~/.config/dmc` and
`~/.local/share/dmc` (on Windows `%AppData%\dmc`) too when you no longer want its settings and the history of the jobs, and
`~/.local/share/dmc-door`, which has the keys of the door. A line that was added for the `PATH` stays; nothing else needs it.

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

`dmc machines` also names the agents that are older than the controller, and says what to type for each:
`dmc agent update <name>`, or, for one that is too old for that command, what somebody does once by hand. They go on working
and their machines take jobs. Only where it says `needs`, the machine takes no new job until its agent is updated: see
[Update and remove](#update-and-remove).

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

`dmc agent add <name>`, typed on your computer, writes the file of the new machine, prints one line to paste there, and, if
the machine is to take jobs, opens it when a test has passed; a machine without `ssh` needs none, see below. If you choose
so in its menus, it also makes a key only for dmc, `~/.ssh/dmc_ed25519`, and adds the entry for the machine to
`~/.ssh/config` on your computer; the file from before is kept beside it. `dmc agent remove <name>` forgets its key, cuts
its connections, and takes it out of the configuration when no job has a seat there; `dmc-agent uninstall` on that machine
removes the agent. The files that the door needs are in [packaging](packaging/README.md).

`dmc agent update <name>` brings a newer `dmc-agent` to a machine that takes jobs: over the SSH of its jobs, from
`~/.config/dmc/agents` on your computer, where you have put the files of a release and their `SHA256SUMS`. It asks
first, and then the agent there does [the rest](#update-and-remove). Without a name it lists the agents that are older than
the controller.

A machine that takes jobs from other computers needs an SSH server. On Windows `dmc-agent install` sets up one that
only that computer itself can reach. On Linux it uses the one of the system; where there is none, it asks before it installs
one, and that one listens on port 22 in every network of the computer.

When no runner of a machine has an `ssh`, jobs run there only when they are typed there, and there is no way to test. Then
`dmc agent add <name>` asks whether it shall stay like that. After a yes it closes the machine, and everything in it, for
new jobs before it prints the line, and opens it when the computer that has joined with that line has connected. An agent
from before that still comes over SSH does not count for the new one.

Whoever has the line can use it, also when you have ended the command. So type it again then: it goes on from there. If
nobody has joined, it can open a machine that was open before again as it was. If a computer has joined, it says when, and
which name that computer gives its account. Where nothing can be tested, it asks whether that is the right computer, and the
machine stays closed until you say so; so it does for a machine that is only measured, because a runner can be written for
it later. With an `ssh` the test follows: when `ssh` asks about a fingerprint there, compare it with the one on the screen
of the machine.

`dmc speedtest <name>` measures a machine behind the door in some 25 seconds. First the door measures its way to that
machine, the speed in each direction and the round trip, and then your computer measures its own way to it.

- The first part is the way from the controller, not from the computer where you type.
- It is the speed of one encrypted TCP connection. Of each direction the first 2 seconds are left out and the next 6
  are counted, with at most 1 GB sent.
- It takes speed from a job on one of the two computers, and a job from it. So it refuses while a job has a seat there, and
  stops when one gets a seat; `--force` measures all the same.
- The door rests for a minute after each test, and `speed_gb_per_day` in `agent.toml` on that machine limits a day: 10 when
  it is not given, both directions together, and 0 allows none. `--force` does not change these two.
- When only one part could be measured, that one is printed, and the exit code is 69.

The door is made for one network: do not open its port to the internet.

### The icon

`dmc-agent` has an icon in the notification area of its computer. Its shape says how things are, not only its colour:

| Icon | What it means |
|---|---|
| Three white blocks and a bow on blue, together a D | Connected, and no job is here |
| The middle block is green and inside the D | A job is here |
| An orange corner with two bars | This computer takes no new job: somebody has paused it, here or on the controller, or there is another reason, such as a full disk |
| Grey, with a red corner and a cross | There is no connection to the controller, or no agent runs |

The corner goes before the green block: a paused computer can still have a job, and the menu says so. In the first minutes
after a start the icon stays as usual, although no new job comes yet.

The pointer on it shows the same in words. Its menu shows what is used of this computer, the jobs here, and why it takes no
new one. In it are also:

- **Pause New Jobs**, for 1 hour, for 8 hours or until you resume. Jobs that run here go on. **Resume New Jobs** ends such a
  pause; one that was made on the controller ends there, with `dmc resume <machine>`.
- **Connection…** opens a page in your browser that checks the way to a controller, and connects this computer with an invite
  code of `dmc agent add`. Before the first time the line is **Connect to a Controller…**.
- **Quit**, on Windows. It ends the agent too: this computer is then not measured and takes no new job. When a job is here, it
  first says what becomes of it, and asks. The agent and its icon come back when you sign in again, unless **Start at Sign-In**
  is off.
- **Hide This Icon**, on Linux, in the place of Quit. Only the icon goes. The agent is a service of its own and goes on. The icon
  comes back at the next sign-in, unless **Show This Icon at Sign-In** is off.

`dmc-agent tray` brings it back at once. On Linux type `~/.local/bin/dmc-agent tray`: it shows the icon for as long as that
command runs. On Windows it starts the agent with its icon, and turns Start at Sign-In on again:

```
& "$env:LOCALAPPDATA\dmc-agent\dmc-agent.exe" tray
```

On Linux the desktop has to show icons of the kind StatusNotifierItem. KDE Plasma does; GNOME needs an extension for it, such as
AppIndicator. Where nothing shows them, `dmc-agent tray` says so after a minute and ends, and the agent works all the same:
`dmc-agent status` says what the icon would.

### The screen

`dmc screen` shows for each machine what is free of its threads, its RAM and its disk and, where the window has room, its
CPU in the last hour. Below that are the jobs that run and those that wait. Tab goes from list to list, the arrows move the
mark, and Enter opens the page of a job or of a machine. The page of a machine has charts of its CPU, its RAM and its
drives; ← and → change between the last hour, 6 hours, 24 hours and 7 days. `?` explains every sign and every key.

`dmc screen --refresh 250` refreshes one screen at another rate, and `+` and `-` change it while it runs. That changes
nothing for the queue. `refresh_ms` can: when one round of an agent takes longer than `refresh_ms`, its reports come
slower than that, and a seat whose work has ended is given back later, never earlier. The same holds for an agent of
version 0.1.0, which reports every 5 seconds: update the agents soon after the controller.

### Faster ways for the data of a job

The data of `dmc run --there` to a machine behind the door goes through the controller, encrypted from end to end. Two
settings can make that faster. Each is off until somebody turns it on. When such a way does not work, dmc says once why, and
that command goes the usual way.

**Another ssh, on your computer.** The one that comes with Windows can be slow. In `client.toml`, above `[agent]`:

```
ssh_for_jobs = 'C:\Program Files\Git\usr\bin\ssh.exe'
```

Only jobs use it. For a machine whose `ProxyCommand` is `dmc connect <name>` it goes to the controller by itself. Your
`~/.ssh/config` stays as it is. Delete that line before you put an older dmc on your computer: that one refuses it.

**A direct connection, when both computers are in one network.** Somebody types this on the machine that gets the jobs:

```
dmc-agent direct on            # --port 7444 is the usual one
```

- It prints the command that opens the firewall for this program, for an administrator to type. `dmc-agent direct status`
  says what is known of that, and `dmc-agent direct off` turns it off again.
- Within seconds the agent tells the controller that it is on, and from then on `dmc run --there` and `dmc attach` ask for the
  direct way each time, which takes about as long as one more SSH login to the controller. While it is off, nobody asks, and
  nothing is said about it. When it is on and does not work, one line says why. A job that has waited in the queue goes by
  what the controller said when you typed its command.
- The port is closed until your `dmc` asks through the door, which only the key of the owner can. Then it is open for 20
  seconds, for the addresses of your computer only. Everybody else is cut off before a byte.
- Behind it is the SSH server for jobs, with the same keys as before. Your ssh takes only the server key that it knows by the
  `HostKeyAlias` of the machine, so another computer at that address gets nothing.
- Only dmc 0.4.0 or a newer one can ask, on your computer and on the controller. Turn it off before you put an older
  `dmc-agent` there: that one refuses `direct_port` in its `agent.toml`.

### How fast the lines are

`dmc machines` also says how fast bytes get from each agent to the controller, and from the machine on which a job was typed
to the one on which it runs. Each way is measured for half a second: every 4 hours, after an agent has connected, and before
the command of `dmc run` when the last figure is older than 30 minutes. That holds a job up by at most 5 seconds, and never
makes it fail. When a line could not be measured before a job, no other job waits for it for 4 hours.

Nothing is measured while another job has a seat on one of the two computers, and a measurement stops when one gets a seat.
A machine is not measured from here when its runner has no `ssh`, or when an older dmc is there; `dmc machines` says why.

The figure is what goes through one connection of the ssh that dmc starts, or through the door, and not what the cable could
carry. `dmc speedtest` and a job with `--there` measure the way that the data of `dmc run --there` takes, also when that is
one of the faster ones above. A job without `--there` is measured without the direct connection. Both figures stand in the same
place: the last one counts, and for half an hour no other job measures again. A script that calls another ssh can get more: on
Windows the one of Git Bash may send several times as fast. The figure decides nothing.

[`dmc screen`](#the-screen) shows both figures too: that of the controller beside each machine, and that of a job on the page of
the job. [`dmc test`](#test-a-machine) shows the one between the machine and the controller.

`measure_speed = false` in `machines.toml` turns this off. Delete that line before you put a controller of before 0.4 back:
that one refuses the file and does not start. `dmc speedtest <machine>` measures at once, also then, and its result takes the
place of what was known. For a machine whose agent comes over SSH it measures the way from your computer, and for the name of
your computer the way from there to the controller. Typed in WSL, that one is measured with the ssh of WSL, so it is only
printed: the table keeps the figure of the agent. `speed_gb_per_day` counts what is measured over there with `dmc-agent`.

### Test a machine

`dmc test` sends a small job to each machine on the ways of every other job, and says where it does not get through. Any
machine can be named, more than one too, and those inside it are tested with it:

```
dmc test                       # every runner that can be reached from here
dmc test win-1 --quick         # the same as without --quick
dmc test win-1 --full --image busybox@sha256:<digest>
```

**`--quick`** takes about a minute at most for each runner. It asks for a seat of 0.5 threads and 128 MiB, signs in, runs one
command, looks at what comes back, and waits until the seat is free again.

It signs in with the usual ssh. To a machine with `dmc-agent` the commands and their data then go as those of `dmc run --there`:
over a direct connection when that is on there, and with `ssh_for_jobs` when `client.toml` names one. When one of these does not
work, the test goes on over the next one, as a job does, and the result says which one it was and why. That is no failure. Only
when they hang until the time of the test is over, it has failed, and the result says that no way had answered.

**`--full`** does the same first. Then it waits up to two minutes for a second seat, of 2 threads and 1 GiB, and does what that
machine has, in at most 10 minutes for all:

| Step | What it looks at | Which machines |
|---|---|---|
| `data` | 64 MiB there and back, unchanged | with `dmc-agent` |
| `load` | Whether `dmc job` shows the 2 threads and 512 MiB that it uses for 30 seconds | with `dmc-agent`, but not in WSL; Linux without it, when `systemd-run` is there |
| `cut` | Its line breaks once, and all of the output comes all the same | with `dmc-agent` |
| `stop` | A command that is told to end has ended within 25 seconds | with `dmc-agent` |
| `container` | A container gets the limits of the seat, and a process in it that asks for more memory is killed | Linux and WSL whose runner has the label `docker` |
| `clean` | No container and no unit of the job is left | all |

- **It never loads an image.** `--image` names one with `sh` that is in the Docker of that machine already. Without it, or when
  the image is not there, the step `container` is left out, and the machine counts as not tested. The name has to have its
  digest, 64 digits behind `sha256:`, because only then it is the same image everywhere. Load it once, with `docker pull`;
  `docker images --digests` shows the digest.
- **It removes nothing, and leaves nothing.** Each test command ends by itself, and the container is started with `--rm`. What is
  still there at the end is named, and the test has failed. Only the small records that `dmc-agent` keeps of every command stay
  in its folders; it removes them itself after about a week. When `dmc test` is killed, wait two minutes: the next one then
  gives its seat back.
- It starts no WSL, opens no machine that is closed, and waits in the queue like every other job. The jobs are of the project
  `dmc`, so a machine that is only for approved projects needs `dmc allow <machine> --project dmc --until <day>`.
- With the result stands how fast the line between the machine and the controller was when it was measured last. The test itself
  does not measure it, and this figure never makes a test fail: see [How fast the lines are](#how-fast-the-lines-are).
- It cannot be typed inside a `dmc run`.

Exit code 0 means that every runner is ok, 1 that one has failed, and 75 that nothing has failed but something was busy or not
tested. `--json` has every step. `dmc history --project dmc` lists the tests of before.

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

Only containers, and a command of `dmc run --there` on Linux, are held to what the job names with `--cpus` and `--mem`. Any
other command is only counted, on Linux and in WSL as on Windows: nothing stops it when it takes more, and other jobs then
have less than they were promised.

## What it is not

- **No security boundary.** It helps people who trust each other to share; see [SECURITY.md](SECURITY.md).
- **No cluster scheduler.** It does not copy your code to another machine, or run a job again after a restart.

## License

[Apache-2.0](LICENSE). The programs also contain work of others: [THIRD_PARTY_LICENSES](THIRD_PARTY_LICENSES) has its licences.
