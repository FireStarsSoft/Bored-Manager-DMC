#!/bin/sh
# Puts dmc of the newest release on this computer, for Linux and WSL:
#
#   curl -fsSL https://raw.githubusercontent.com/FireStarsSoft/Bored-Manager-DMC/main/install.sh | sh
#
# With "sh -s -- agent" at its end it is dmc-agent, whose own installer takes over. With "sh -s -- v0.3.0" it is that release and not the
# newest one. Both words work together. The same line again updates.
#
# Beside dmc comes a link with the name devmachinescontroller, which opens its screen.
#
# It writes to ~/.local/bin, and after a yes one line to ~/.bashrc or ~/.zshrc. It starts and stops no service.
#
# DMC_RELEASES is for a mirror and for the tests: the address that stands in the place of https://github.com/.../releases.

# All of it stands in braces: a shell that has got only a part of this file finds no end, and does nothing.
{
set -eu

home=https://github.com/FireStarsSoft/Bored-Manager-DMC
releases=${DMC_RELEASES:-$home/releases}
again='type the same line again'

say() { printf '%s\n' "$*"; }

# stop ends with an exit code and one sentence. It also ends a script that has called it inside of $( ), because of set -e.
stop() {
	code=$1
	shift
	printf 'install.sh: %s\n' "$*" >&2
	exit "$code"
}

# get prints a file of the release, or puts it where -o says. The last line is what the server has answered.
get() {
	name=$1
	shift
	code=0
	curl -sSL --proto "$secure" --proto-redir "$secure" --connect-timeout 20 --speed-limit 1 --speed-time 60 \
		-w '\n%{http_code}' "$@" "$from/$name" || code=$?
	case $code in
	0) ;;
	23) stop 1 "the file cannot be written to $bin, and the line above is what curl says about it. Is the disk full? Nothing was installed." ;;
	*) stop 1 "the download did not work, and the line above is what curl says about it. Check the network of this computer, then $again. Nothing was installed." ;;
	esac
}

# answered stops when the server has not given the file. The second word is what it means that there is none.
answered() {
	case $1 in
	200) ;;
	404) stop 1 "$2 Nothing was installed." ;;
	403 | 429) stop 1 "the server refuses the download, or limits how often this network may ask (it says $1). Wait some minutes, then $again. Nothing was installed." ;;
	*) stop 1 "the server has a problem of its own (it says $1). Try it later. Nothing was installed." ;;
	esac
}

# This script comes through a pipe, so what is typed can only come from the terminal itself.
terminal() { (: </dev/tty >/dev/tty) 2>/dev/null; }

# yes asks a question to which Enter and every other word than yes is a no.
yes() {
	terminal || return 1
	printf '%s [y/N] ' "$1" >/dev/tty
	answer=
	read -r answer </dev/tty || :
	case $answer in
	y | Y | yes | Yes | YES) return 0 ;;
	esac
	return 1
}

sum() {
	set -- "$(sha256sum <"$1")"
	printf '%s' "${1%% *}"
}

# called is a program with its version, such as dmc 0.3.0.
called() {
	text=$("$1" version </dev/null 2>/dev/null) || return 1
	case $text in
	"$program "*) printf '%s' "${text%%,*}" ;;
	*) return 1 ;;
	esac
}

# hand gives the terminal to the installer of dmc-agent, which looks at this computer and asks its own questions.
hand() {
	code=0
	if terminal; then
		"$1" install </dev/tty || code=$?
	else
		"$1" install </dev/null || code=$?
	fi
	exit "$code"
}

# in_path sees to it that the word dmc finds the program.
in_path() {
	found=$(command -v dmc || :)
	case :$PATH: in
	*:"$bin":*)
		[ "$found" = "$target" ] || say "But the word dmc starts another program, $found, which comes first in your PATH."
		return
		;;
	esac
	line='export PATH="$HOME/.local/bin:$PATH"'
	file=
	case ${SHELL:-} in
	*/bash) file=$HOME/.bashrc ;;
	*/zsh) file=${ZDOTDIR:-$HOME}/.zshrc ;;
	esac
	if [ -n "$file" ] && grep -qxF "$line" "$file" 2>/dev/null; then
		say "Open a new terminal: there the word dmc finds it."
		return
	fi
	if [ -n "$file" ] && yes "$bin is not in your PATH. Add it, with one line in $file?"; then
		printf '\n%s\n' "$line" >>"$file" || stop 1 "$file cannot be written. $target is installed."
		say "Added. Open a new terminal: there the word dmc finds it."
		return
	fi
	say "$bin is not in your PATH, so type $target, or add this line to ${file:-the start file of your shell}:"
	say "  $line"
}

# name_screen puts the other name of dmc beside it. The link has no folder in it, so it leads to whatever dmc is there. What is not from here
# stays, and without the link everything else works.
name_screen() {
	link=$bin/devmachinescontroller
	leads=$(readlink "$link" 2>/dev/null || :)
	case $leads in
	dmc | "$target") return ;;
	esac
	if [ -n "$leads" ] || [ -e "$link" ]; then
		say "$link is not from here, so it stays as it is. The screen opens with $target screen."
	elif ln -s dmc "$link" 2>/dev/null; then
		say "The name devmachinescontroller opens the screen of dmc."
	else
		say "$link cannot be made. The screen opens with $target screen."
	fi
}

program=dmc
version=
for word; do
	case $word in
	agent) program=dmc-agent ;;
	*[!0-9A-Za-z.-]*) stop 2 "only two words can stand here: agent, and a version such as v0.3.0. Nothing was changed." ;;
	v[0-9]* | [0-9]*) version=v${word#v} ;;
	*) stop 2 "only two words can stand here: agent, and a version such as v0.3.0. Nothing was changed." ;;
	esac
done

case $(uname -s) in
Linux) ;;
MINGW* | MSYS* | CYGWIN*) stop 2 "this is for Linux and WSL. For Windows, $home has a line for PowerShell. Nothing was changed." ;;
*) stop 2 "this is for Linux and WSL, and this computer has another system. Nothing was changed." ;;
esac
case $(uname -m) in
x86_64 | amd64) kind=linux-amd64 ;;
aarch64 | arm64) kind=linux-arm64 ;;
*) stop 2 "there are files for x64 and arm64 only, and this computer is $(uname -m). Nothing was changed." ;;
esac
[ "$(id -u)" != 0 ] || stop 2 "type this as the person who uses this computer, without sudo and not as root. Nothing was changed."
for tool in curl sha256sum mktemp; do
	command -v "$tool" >/dev/null || stop 1 "the program $tool is missing. Install it with the package manager of this system, then $again. Nothing was changed."
done
case $releases in
https://*) secure='=https' ;;
http://127.0.0.1[:/]*) secure='=http' ;; # a test on this computer
*) stop 2 "DMC_RELEASES has to begin with https://. Nothing was changed." ;;
esac

bin=$HOME/.local/bin
target=$bin/$program
[ ! -d "$target" ] || stop 1 "$target is a folder, and the program needs that name. Nothing was changed."

if [ -n "$version" ]; then
	from=$releases/download/$version
	none="there is no release $version. $releases lists them."
else
	from=$releases/latest/download
	none="there is no release at $releases. README.md there says how to build dmc from its source."
fi
sums=$(get SHA256SUMS)
answered "${sums##*
}" "$none"
file=$program-$kind
want=$(say "$sums" | sed -n "s/^\([0-9a-f]\{64\}\)  $file\$/\1/p")
[ -n "$want" ] || stop 1 "this release has no file $file. $releases lists others. Nothing was installed."

old=
if [ -e "$target" ]; then
	starts=yes
	old=$(called "$target") || starts= old="a $program that does not start"
	if [ -n "$starts" ] && [ "$(sum "$target")" = "$want" ]; then # one that does not start is loaded again: it can have lost its rights
		say "$old is up to date: $target"
		[ "$program" = dmc ] || hand "$target"
		name_screen
		in_path
		exit 0
	fi
	if [ "$program" = dmc-agent ]; then
		if ! terminal; then
			say "$old is installed here. An update restarts the agent, and nobody can be asked here, so nothing was changed. Type the same line in a terminal of this computer."
			exit 10 # as dmc-agent install does then
		fi
		if ! yes "$old is installed here. An update restarts the agent. Update it?"; then
			say "Left as it was."
			exit 1
		fi
	fi
fi

mkdir -p "$bin" || stop 1 "$bin cannot be written. Nothing was installed."
new=
trap '[ -z "$new" ] || rm -rf "$new"' EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM
# It is beside the target, so that the last step is only a new name.
new=$(mktemp -d "$bin/.dmc-install.XXXXXX") || stop 1 "$bin cannot be written. Nothing was installed."
say "Loading $file from $from"
answer=$(get "$file" -o "$new/$program")
answered "${answer##*
}" "this release lists $file and does not have it."
[ "$(sum "$new/$program")" = "$want" ] ||
	stop 1 "the file that came is not the one in SHA256SUMS of the release, or not all of it. Perhaps a new release has just come: $again. When it stays so, do not use that file, and tell the project. Nothing was installed."
chmod 755 "$new/$program"
now=$(called "$new/$program") || stop 1 "the new program does not start on this computer. Nothing was replaced."

[ "$program" = dmc ] || hand "$new/$program"
mv -f "$new/$program" "$target" || stop 1 "$target cannot be replaced. Nothing was installed."
if [ -n "$old" ]; then
	say "Updated: $target was $old and is $now now."
	say "What runs with it goes on with the old one until you restart it: the controller, the door or the agent with systemctl --user restart dmc-controller (or dmc-door, dmc-agent), and an open dmc screen."
else
	say "Installed: $target ($now)."
fi
name_screen
in_path
exit 0
}
