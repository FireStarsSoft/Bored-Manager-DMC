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
  look      queue, machines, job, mine, history, screen, probe, test
  owner     pause, resume, allow, drop, speedtest,
            agent add, agent line, agent update, agent remove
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

The first line is JOB=<id>, the last one is as here. With > file both go there:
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

Only containers, and a command of --there on Linux, are held to the amount that
you name. Any other command is only counted. Git Bash on Windows changes paths
like /srv/data in arguments: put MSYS_NO_PATHCONV=1 before dmc.
A timeout that ends the whole process group gives the command SIGTERM twice.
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

const moreTest = `A machine is named by its ID or its name, as in dmc machines, and those inside
it are tested too. Without a name it is every runner that can be reached from
here. The job is one of the project dmc with 0.5 threads and 128 MiB: seat
(20 s), way (the usual ssh signs in, for another computer), command (stdin,
stdout, stderr, DMC_* and the exit code), back (the seat is free again). It
starts no WSL, and opens no machine that is closed. Where dmc-agent is, the
commands go as those of dmc run --there: over a direct connection when that is
on there, and with ssh_for_jobs of client.toml. When one of these does not work,
the next one is taken, and the result says why. How fast the line to the
controller was when it was measured last stands there too, where that is known.
It never makes a test fail.

--full then waits up to 2 minutes for a second seat, and does what the machine
has: data (64 MiB there and back), load (what dmc job measures of 2 threads and
512 MiB in 30 s), cut (its line breaks once), stop (a command is told to end),
container (it gets the limits of the seat, and who asks for more is killed),
clean (nothing is left). data, cut and stop need dmc-agent there, container the
label docker. container needs --image too: without it such a machine counts as
not tested. It removes nothing by itself: all of it ends within minutes.

Exit code 0: every runner is ok; 1: one has failed; 2: a wrong request, or typed
inside a dmc run; 3: a named machine is not there, has no runner, is too small,
does not let the project dmc in, or cannot be reached from here; 69: no answer
from the controller; 75: nothing has failed, but a runner is busy, or was not
tested or not with all steps; 130: stopped by Ctrl-C. Of several the first
counts of 130, 69, 1, 3, 75.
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

const moreSpeed = `A machine behind the door is measured twice: the door measures its line to the
agent there, in some 20 seconds, with at most 1 GB each way, of which the first
2 seconds are left out; then this computer measures its own way to it, over the
ssh that the data of a job takes. A machine whose agent comes over SSH has only
the second one. The name of this computer measures its line to the controller;
from WSL that is another ssh, and its figure is not put into the tables.
A job on one of the two computers would lose speed by it, and disturb it.
dmc machines, dmc job, dmc screen and dmc test show the results. No test fails
by them. measure_speed does not stop this.
speed_gb_per_day in agent.toml there says how much may be measured in a day.
Exit code 3: no such machine, no way to it, or it does not allow it; 69: no
controller, door or agent, or one that is too old, or only one half was
measured; 75: not now: a job has a seat there or here (see --force), something
else is measured, the door rests for a minute, or it is enough for today.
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
When no runner of the machine has an ssh, its jobs are only typed there, and
there is nothing to test: it opens when the computer that has joined with the
line has connected. When the command was ended before that, the next one says
who has joined meanwhile. Where nothing is tested, also on a machine that is
only measured, it asks whether that is the right computer, and the machine
stays closed until you say so.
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

const moreUpdate = `Without a machine it lists those whose agent is older than the controller. With
some it takes one after the other, and stops at the first that goes wrong.

It copies the new program over the ssh of jobs, starts it there to see what it
is, and asks you. The agent there then waits until no job runs and no ssh
session goes through it, and puts the new one in its place. It never stops a
job: a machine that is always busy needs dmc pause <machine> first. When the new
one does not connect within 3 minutes, the one before comes back. Ctrl+C takes
your yes back; without that it counts for 24 hours. When a yes to the same
program is there already, dmc only follows it, and does not make it longer.

For a machine that is only measured it prints a line to type there, but only
when the controller gives away the same file as the one here.

Exit code 0: each has the new version; 1: you have said no; 2: the files here
are not right, or nobody is here to answer; 3: it has to be done by hand, there;
69: it keeps the old one, or cannot be asked; 130: Ctrl+C.
`

const moreAgent = `dmc agent add <name>, dmc agent line <kind>, dmc agent update <machine> and
dmc agent remove <name> are for the owner, on his own computer: they let other
computers in, which then run dmc-agent. Each has its own --help. Without such a
word:

It reads the part [agent] of client.toml. On Windows it also measures WSL, and
never starts it; inside WSL there is no agent. Run it as a normal user in the
session of the desktop.
`
