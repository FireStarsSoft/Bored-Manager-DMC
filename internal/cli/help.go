package cli

// Each text here fits in a window of 80 x 30. What dmc run --help says about the flags comes on top of moreRun.

const brief = `Usage: dmc <command> [flags]

  dmc run --project shop --name e2e --desc "Smoke test of main" \
          --cpus 8 --mem 6g -- ./ci/e2e.sh

runs a heavy job when there is room for it. dmc --help says how, and lists the
commands. dmc queue shows what runs and what waits.
`

const teach = `dmc shares a few machines: a heavy job starts when there is room for it, and no
running job is ever stopped to make room.

  dmc run --project shop --name e2e --desc "Smoke test of main" \
          --cpus 8 --mem 6g -- ./ci/e2e.sh

Name the most threads and memory (6g: 6 GiB) that the whole job will need. dmc
waits for a seat, runs the command here, gives the seat back and ends with the
exit code of the command. This can take hours: run it in the background.
The command has to go to the machine in $DMC_MACHINE (an SSH alias, or local)
by itself, and give its containers the label $DMC_LABEL.

Exit code 125: the command was not started. The last line, DMC_RESULT, has the
reason in code=: 2 a wrong request, 3 no machine can ever take it, 69 no answer
from the controller, 75 it still waits: dmc run --ticket j142 -- ./ci/e2e.sh

After a restart, or in a new session: dmc mine --project shop

Commands:
  jobs      run, lease, wait, attach, stop, release, cancel
  look      queue, machines, job, mine, history, screen, probe
  owner     pause, resume, allow, drop, speedtest
  services  controller, door, agent, gateway
  other     connect, help, version

dmc help <command> says what a command does and lists its flags.
`

const moreRun = `The command behind -- runs here (but see --there) and has in its environment:
  DMC_MACHINE       where to work: an SSH alias, or local
  DMC_RUNNER        the runner that was chosen
  DMC_CPUS, DMC_MEM what it may use: docker run --cpus "$DMC_CPUS" \
                    --memory "$DMC_MEM" --memory-swap "$DMC_MEM" ...
  DMC_LABEL         for its containers: docker run --label "$DMC_LABEL" ...
  DMC_PREFIX        for names: docker compose -p "$DMC_PREFIX" ...
  DMC_JOB           the ID of the job

The first line is JOB=<id>, the last one
  DMC_RESULT id=j142 started=yes state=released exit=0 code=0
The exit code is that of the command. It is 125 when the command was not
started, and 126 or 127 when it cannot be run or is not there. code= then has
the reason: 2, 3, 69 and 75 as in dmc --help, 4 the job is over or no drive is
right now, 5 another dmc run works in its seat, 76 its machine restarted.

--there runs the command on the machine of the seat, without a shell: --there --
bash -s < job.sh. It starts in $DMC_DIR, the folder of the project on a drive
there ($DMC_DRIVE), and $TMPDIR goes when it ends. Ctrl-C or dmc stop <id> ends
it. Cut off, it goes on: dmc attach <id> comes back to it. After 30 minutes it
is suspended, and ended 24 hours later (code 76), if dmc job says nothing else.

Ctrl-C or SIGTERM while it waits: the job keeps its place. Go on with
dmc run --ticket <id> -- <command>. A dmc run inside another one works in the
seat of that one. --lease <id> runs one more step in a seat that is there.

In Git Bash on Windows write MSYS_NO_PATHCONV=1 before dmc when an argument is
a path of another machine, such as /srv/data: it is changed otherwise.
A timeout that ends the whole process group gives the command SIGTERM twice.
dmc run ... > file also puts JOB= and DMC_RESULT into the file.
`

const moreLease = `It prints JOB=<id> at once, and when the seat is there RUNNER=, MACHINE=, NODE=,
CPUS=, MEM=, PREFIX=, LABEL= and WHY=. Exit code 75: not yet; go on with
dmc wait <id>. Nobody holds this seat: it lives as long as containers with
LABEL, or units named dmc-PREFIX, are seen to run. Work that cannot be seen
needs dmc run. Run steps in the seat with dmc run --lease <id> -- <command>: a
dmc run without it asks for a second seat. Give the seat back with
dmc release <id>. Inside a dmc run there is a seat already: exit code 2.
`

const moreWait = `It prints the seat like dmc lease. For a job of dmc run use
dmc run --ticket <id> -- <command> instead. Exit code 75: not yet, wait again;
4: the job is over; 76: its machine restarted. A job for which no command waits
is parked after 2 minutes: it lets others pass, and keeps its place for
24 hours at most.
`

const moreJob = `The line warning=overheated means: the machine is far too hot, stop the work.
Exit code 76: the machine of the job restarted, look at what was left behind.
`

const moreAttach = `Type it on the computer that sent the job, when its dmc run is gone. It prints
all that the job has printed, follows it to its end, gives the seat back, and
ends with the exit code of the command and a line DMC_RESULT, as dmc run does.
What it has fetched is then deleted over there; without it that is kept for
7 days. Ctrl-C ends the job.

Exit code 125: there is no end to tell, and code= has the reason: 3 nothing was
sent with --there, or not from here; 4 somebody has fetched it before; 5 its
dmc run is still there, or only a part of its stdin had arrived: then end it
with dmc stop <id>; 69 no answer from that computer.
Exit code 76: look at what is left before you run it again. The job was ended
because nobody came back to it for too long, or it is lost, or it was a script
of several steps here: then each step is shown with its code, and what would
have come after them was not done.
`

const moreStop = `The command gets a Ctrl-C (Windows: Ctrl-Break) and has 10 seconds to clean up.
Then it is ended with everything that it has started; a second dmc stop does
that at once. A suspended job wakes up for it. Containers go on: a script that
starts some has to stop them when it is told to end. Who is connected to the job
stays that and gets its output and its exit code.

Exit code 0: nothing of it runs any more; 3: it was not sent with --there, has
not started there yet, or you may not give its seat back; 4: no such job;
5: what ran has ended, but a dmc run still has its seat: a script that sends
steps goes on, and has to be ended where it was typed; 69: no answer from that
computer; 75: it has not ended yet. The one who sits at that computer types
dmc-agent stop <id>.
`

const moreMachine = `<machine> is its ID or its name, as in dmc machines.
`

const moreConnect = `In ~/.ssh/config on this computer:
  Host win-2
    User anna
    ProxyCommand dmc connect %h
    HostKeyAlias win-2
    ServerAliveInterval 30
    ForwardAgent no
Then ssh, scp, sftp and docker -H ssh://win-2 reach it. dmc only carries bytes:
ssh signs in over there by itself, with your key. The way to the controller is
that of every command, and has to be yours: a key for CI or for an agent cannot
do this. Exit code 0: the connection has ended; 3: no such machine, or no SSH
for jobs there; 69: no door, no agent of that machine, or an SSH server that
does not answer; 75: too many connections, try again later; 255 and 127: ssh
did not get to the controller.
`

const moreSpeed = `It takes some 20 seconds, and at most 1 GB each way: first to the agent, then
from it, over one encrypted TCP connection through the door. The first 2 seconds
of each way are left out and the next 6 are counted, where the bytes arrive. A
job over there would lose speed by it, and disturb it.
speed_gb_per_day in agent.toml there says how much may be measured in a day.
Exit code 3: no such machine at the door, such as one that comes over SSH, or it
does not allow it; 69: no door, no agent of that machine, or it is too old; 75:
not now: a job has a seat there (see --force), the door has measured within the
last minute, or the machine has done enough for today.
`

const moreDoor = `It listens on one port, for agents that do not come over ssh. Each has a key of
its own, which says which machine it is of and lets it do nothing but report and
wait to be called. You reach the door over a socket that only you can open. It
runs beside dmc controller, as the same user.
`

const moreAdd = `It asks what the machine is for, writes ~/.config/dmc/machines.d/<name>.toml on
the controller and restarts that; when it does not come back, the file is taken
out again. Then it prints the line to paste on the new machine, waits for it,
tests the way for jobs, and opens it. Until then no job goes there, and dmc
resume does not change that. The same command goes on where the one before was
ended. A machine that you have paused yourself stays paused.
When you choose so in its menus, it also makes the key ~/.ssh/dmc_ed25519 and
adds the entry to ~/.ssh/config here; the file from before is kept beside it.
The controller must run as a user service there, with dmc door beside it.
`

const moreRemove = `Its key is forgotten and all its connections are cut, also those of jobs. What
dmc allow has given there is taken back. The machine leaves the configuration
when no job has a seat there; else its jobs are listed. One that stands in
machines.toml, or in a file with others, is taken out by hand: this command
says how, and asks before it does the rest.
`

const moreAgent = `dmc agent add <name>, dmc agent line <kind> and dmc agent remove <name> are for
the owner, on his own computer: they let other computers in, which then run
dmc-agent. Each has its own --help. Without such a word:

It reads the part [agent] of client.toml. On Windows it also measures WSL, and
never starts it; inside WSL there is no agent. Run it as a normal user in the
session of the desktop.
`
