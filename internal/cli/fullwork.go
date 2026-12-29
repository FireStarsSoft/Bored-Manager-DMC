package cli

import (
	"fmt"
	"strings"
	"time"

	"github.com/FireStarsSoft/Bored-Manager-DMC/internal/view"
)

// The scripts of dmc test --full. Each ends by itself, because nobody ends it when this dmc is killed, and what is started in the background
// goes with the unit, the container or the job object around it. There is no ' and no \ in one for sh: they go through several shells, and
// through wsl.exe, and most of them stand in quotes there.

// loadFor is how long the step load works.
const loadFor = 30 * time.Second

func echoScript(within time.Duration) string {
	return fmt.Sprintf("if command -v timeout >/dev/null; then timeout %d cat; else cat; fi; exit %d", int(within/time.Second), quickExit)
}

func echoPower(within time.Duration) string {
	return fmt.Sprintf("$o = [Console]::OpenStandardOutput(); if (-not [Console]::OpenStandardInput().CopyToAsync($o).Wait(%d)) { exit 9 }; $o.Flush(); exit %d", within.Milliseconds(), quickExit)
}

// loadScript keeps two threads busy and holds memory: tail keeps all of a line that does not end.
func loadScript(mark string, mem int64, long time.Duration) string {
	return fmt.Sprintf("b=; for i in 1 2; do (while :; do :; done) & b=\"$b $!\"; done; (head -c %d /dev/zero; sleep %d) | tail -n 1 >/dev/null; kill $b; echo %s; exit %d",
		mem, int(long/time.Second), mark, quickExit)
}

func loadPower(mark string, mem int64, long time.Duration) string {
	return fmt.Sprintf("$b = New-Object byte[] %d; for ($i = 0; $i -lt $b.Length; $i += 4096) { $b[$i] = 1 }; $t = [DateTime]::UtcNow.AddSeconds(%d).Ticks; "+
		"$w = 1..2 | ForEach-Object { [PowerShell]::Create().AddScript(\"while ([DateTime]::UtcNow.Ticks -lt $t) { }\") }; $h = $w | ForEach-Object { $_.BeginInvoke() }; "+
		"while ([DateTime]::UtcNow.Ticks -lt $t) { Start-Sleep -Milliseconds 100 }; [GC]::KeepAlive($b); [Console]::Out.Write(\"%s`n\"); exit %d", mem, int(long/time.Second), mark, quickExit)
}

// inUnit runs a script as a unit of the user with the limits of the seat. It ends at the latest after most, and as soon as stdin does: that is
// when the one who has sent it is gone.
func inUnit(mark, unit, script string, size view.Amount, most time.Duration) string {
	watched := "exec 3<&0; (cat <&3 >/dev/null; kill $$) & " + script
	watched = strings.ReplaceAll(watched, "$", "$$") // systemd makes one of two, also where the shell needs both
	return fmt.Sprintf(`command -v systemd-run >/dev/null || { echo %s no-systemd; exit 0; }; %sexec systemd-run --user --quiet --wait --pipe --collect --unit=%s `+
		`-p RuntimeMaxSec=%d -p TimeoutStopSec=5 -p CPUQuota=%d%% -p MemoryMax=%d -p MemorySwapMax=0 -- /bin/sh -c '%s'`,
		mark, forUser, unit, int(most/time.Second), size.CPU/10, size.Mem, watched)
}

// forUser is what systemctl --user needs, and a command that ssh starts does not always have.
const forUser = `XDG_RUNTIME_DIR="${XDG_RUNTIME_DIR:-/run/user/$(id -u)}"; export XDG_RUNTIME_DIR; `

// linesScript prints a hundred lines and rests, so many times.
func linesScript(mark string, rounds int, rest string) string {
	return fmt.Sprintf(`i=0; while [ $i -lt %d ]; do i=$((i+1)); n=0; while [ $n -lt 100 ]; do n=$((n+1)); echo "%s $i $n"; done; sleep %s; done; exit %d`, rounds, mark, rest, quickExit)
}

func linesPower(mark string, rounds, rest int) string {
	return fmt.Sprintf("foreach ($i in 1..%d) { foreach ($n in 1..100) { [Console]::Out.Write(\"%s $i $n`n\") }; Start-Sleep -Milliseconds %d }; exit %d", rounds, mark, rest, quickExit)
}

func linesOf(mark string, rounds int) string {
	var b strings.Builder
	for i := range rounds {
		for n := range 100 {
			fmt.Fprintf(&b, "%s %d %d\n", mark, i+1, n+1)
		}
	}
	return b.String()
}

// waitScript does nothing for a minute. In WSL it also goes when wsl.exe is killed: then its stdin ends.
func waitScript(mark string) string {
	return fmt.Sprintf("echo %s; if command -v timeout >/dev/null; then timeout 60 cat >/dev/null; else cat >/dev/null; fi; exit 9", mark)
}

func waitPower(mark string) string {
	return fmt.Sprintf("[Console]::Out.Write(\"%s`n\"); [Console]::Out.Flush(); Start-Sleep -Seconds 60; exit 9", mark)
}

// boxScript starts the container, with the label of the seat and no limit of its own, and never loads an image. Docker removes it when it ends.
// Its stdin is that of this script: when that ends, it does too.
func boxScript(mark, job, name, image, script string) string {
	return fmt.Sprintf(`if ! s=$(docker image inspect --format ok %[4]s 2>&1 >/dev/null); then case "$s" in *[Nn]"o such image"*) echo "%[1]s no-image "; exit 0;; esac; echo "$s" >&2; exit 89; fi; `+
		`exec docker run --rm -i --pull never --network none --label dmc.job=%[2]s --label dmc.test=%[2]s --name %[3]s %[4]s sh -c '%[5]s'`, mark, job, name, image, script)
}

// limitScript is what runs in the container. It waits until the kernel has the limits of the seat, and asks for no memory before. Then a process
// of its own asks for twice as much. root is /sys/fs/cgroup, with the files of either version of the control groups. It ends after life seconds.
func limitScript(mark, root string, size view.Amount, within, life int) string {
	return fmt.Sprintf(`exec 3<&0; trap "exit 92" TERM; (cat <&3 >/dev/null; kill -TERM $$) & (sleep %[7]d; kill -TERM $$) & `+
		`m() { cat %[2]s/memory.max 2>/dev/null || cat %[2]s/memory/memory.limit_in_bytes 2>/dev/null; }; `+
		`c() { cat %[2]s/cpu.max 2>/dev/null || echo $(cat %[2]s/cpu/cpu.cfs_quota_us %[2]s/cpu/cpu.cfs_period_us 2>/dev/null); }; `+
		`k() { cat %[2]s/memory.events %[2]s/memory/memory.oom_control 2>/dev/null | sed -n "s/^oom_kill //p"; }; `+
		`n=0; until [ "$(m)" = %[3]d ] && [ "$(c)" = "%[4]d 100000" ]; do n=$((n+1)); if [ $n -gt %[6]d ]; then echo "%[1]s limit cpu $(c), memory $(m)"; exit 90; fi; sleep 1; done; `+
		`b=$(k); head -c %[5]d /dev/zero | tail -n 1 >/dev/null; e=$?; echo "%[1]s child $e $b $(k)"; exit %[8]d`,
		mark, root, size.Mem, size.CPU*100, 2*size.Mem, within, life, quickExit)
}

// leftScript names the containers and the units of the job, and waits for so long until there are none. It goes by the clock: a docker that is
// slow must not keep it until nobody listens any more. own is the unit in which it runs itself.
func leftScript(mark, job, unit, own string, docker, units bool, wait time.Duration) string {
	look := ""
	if docker {
		look += fmt.Sprintf(`l=$(docker ps -a --filter label=dmc.job=%s --format "{{.Names}}") || exit 89; `, job)
	}
	if units { // not unit*: that would be j70 for j7 too
		look += fmt.Sprintf(`if command -v systemctl >/dev/null; then r=$(systemctl --user list-units --all --plain --no-legend "%[1]s.*" "%[1]s-*") || exit 88; `+
			`u=$(echo "$r" | while read -r a b; do [ -z "$a" ] || [ "$a" = "%[2]s" ] || echo "$a"; done); fi; `, unit, own)
	}
	return fmt.Sprintf(`%[1]sl=; u=; end=$(($(date +%%s)+%[3]d)); while :; do %[2]s[ -z "$l$u" ] && break; [ $(date +%%s) -ge $end ] && break; sleep 1; done; echo "%[4]s left" $l $u; exit %[5]d`, forUser, look, int(wait/time.Second), mark, quickExit)
}
