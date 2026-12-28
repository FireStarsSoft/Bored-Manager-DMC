# Files for an installation

Nothing here installs anything. Copy what you need, and read it before you do: there is no release yet.

| File | Goes to |
|---|---|
| `dmc-controller.service` | `~/.config/systemd/user/` on the Linux machine of the controller |
| `dmc-door.service` | optional: `~/.config/systemd/user/` on the machine of the controller, for agents that do not come over SSH. It needs `~/.config/dmc/door.toml`, with one line such as `listen = "192.0.2.10:7443"` |
| `dmc-agent.service` | `~/.config/systemd/user/` on each other Linux machine that is measured |
| `machines.example.toml` | `~/.config/dmc/machines.toml` on the controller |
| parts `[node.x]` and `[runner.x]` like those in it | optional: `~/.config/dmc/machines.d/x.toml` on the controller, a file for each machine |
| `client.linux.example.toml` | `~/.config/dmc/client.toml` on a Linux machine |
| `client.windows.example.toml` | `%AppData%\dmc\client.toml` on Windows |
| `authorized_keys.example` | lines for `~/.ssh/authorized_keys` on the controller |
| `ssh_config.example` | entries for `~/.ssh/config` on the machines that connect |

The names in them (`lab-1`, `linux-1`, `win-1`) are examples. All files expect the program at `~/.local/bin/dmc`, on
the controller and on each Linux machine with an agent. In `authorized_keys` and in `program` of `client.toml`, `~`
works too: the login shell of the user on the controller reads it.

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
  the desktop. There is no file for that here.
- **A machine is measured with Docker** only when the user of the agent may use Docker. That right is as good as root.
