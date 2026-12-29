# Files for an installation

Nothing here installs anything by itself. Copy what you need, and read it before you do. The programs come from a release:
[Install](../README.md#install) has the lines.

| File | Goes to |
|---|---|
| `dmc-controller.service` | `~/.config/systemd/user/` on the Linux machine of the controller |
| `dmc-door.service` | optional: `~/.config/systemd/user/` on the machine of the controller, for agents that do not come over SSH. It needs `~/.config/dmc/door.toml`, with one line such as `listen = "192.0.2.10:7443"` |
| `dist/agent-linux`, `dist/agent-windows.exe` | with the door: `~/.local/share/dmc-door/agents/`, under these two names. New computers load them from the door. They are `dmc-agent-linux-amd64` and `dmc-agent-windows-amd64.exe` of a release, or you build them, see below. Replace both with each update of the controller, just before you restart it: it offers them, under its own version, to every older `dmc-agent`. When the door has another folder (`dmc door --dir <folder>`), start the controller with `--agents <folder>/agents`. There is no place for one for Linux on arm64: [The agent](../README.md#the-agent) says what to do there |
| `dmc-agent.service` | only for `dmc agent`, which connects over SSH without the door: `~/.config/systemd/user/` on each other Linux machine that is measured. Never beside `dmc-agent install`, which writes a service of the same name |
| `machines.example.toml` | `~/.config/dmc/machines.toml` on the controller |
| parts `[node.x]` and `[runner.x]` like those in it | optional: `~/.config/dmc/machines.d/x.toml` on the controller, a file for each machine |
| `client.linux.example.toml` | `~/.config/dmc/client.toml` on a Linux machine |
| `client.windows.example.toml` | `%AppData%\dmc\client.toml` on Windows |
| `authorized_keys.example` | lines for `~/.ssh/authorized_keys` on the controller |
| `ssh_config.example` | entries for `~/.ssh/config` on the machines that connect |
| `release.sh` | nowhere: `packaging/release.sh 0.3.0` makes the files of a release in `dist/release-0.3.0`, and sends them nowhere |

The names in them (`lab-1`, `linux-1`, `win-1`) are examples. All files expect the program at `~/.local/bin/dmc`, on
the controller and on each Linux machine with `dmc agent`; one with `dmc-agent` needs no `dmc`. In `authorized_keys` and
in `program` of `client.toml`, `~` works too: the login shell of the user on the controller reads it.

- **The two files of `dmc-agent`**, built in the folder of this repository. Make their folder with `umask 077`, so that
  nobody else can change what new computers run:

  ```
  V="-X github.com/FireStarsSoft/Bored-Manager-DMC/internal/host.Version=<version>"
  CGO_ENABLED=0 GOOS=linux   GOARCH=amd64 go build -trimpath -ldflags "$V" -o dist/agent-linux ./cmd/dmc-agent
  CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "$V" -o dist/agent-windows.exe ./cmd/dmc-agent
  ```

  Write a version of your own for `<version>`, a new one for each build: without it the program calls itself `dev`.

- **`machines.d`** is for machines that come and go: each has a file of its own, and `machines.toml` stays as it is.
  [Several machines](../README.md#several-machines) has the rules.
- **A user service stops when its user logs out**, unless `loginctl enable-linger` was run for that user.
- **Each agent needs a key of its own.** The line in `authorized_keys` ties it to one machine and lets it do nothing
  but report. A second agent that comes with the same key takes the place of the first, and the first one ends.
- **CI needs a key of its own too**, the alias `lab-1-ci`, and a `client.toml` of its own that `DMC_CONFIG` names.
- **There are limits**, so that one key cannot fill the controller: 500 jobs that have not ended, 50 of them
  asked for with the key of CI on one machine, and 100 connections with one key that is not the owner's. When the
  500 or the 50 are full, the oldest parked job of CI makes room, and a key of CI ends only those of its own machine.
  With none parked, the new job is refused.
- **The agent on Windows** also measures WSL, and there is none inside WSL. It runs as a normal user in the session of
  the desktop. There is no file for that here: `dmc-agent install` sets up
  its own.
- **A machine is measured with Docker** only when the user of the agent may use Docker. That right is as good as root.
