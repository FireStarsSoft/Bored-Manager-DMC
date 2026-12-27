# Security

Please report a vulnerability in private: open the **Security** tab of this repository and choose **Report a
vulnerability**. Do not open a public issue for it.

There is no release yet, so no version is supported. This page will name the supported versions with the first release.

## What this tool does not protect

`dmc` shares machines between people and programs that already trust each other. A seat is an agreement, not a wall:

- anyone who can log in to a machine can start work there without asking for a seat;
- everyone who can log in to the controller's account can use every command. A key that was restricted to one role is
  meant to stay in that role;
- limits on CPU and memory are set to keep a machine usable, not to contain hostile code.

A report that one of these three is possible describes the design. A way to run a command, read a file or reach a machine
that the caller could not reach before, or to leave the role of a restricted key, is a vulnerability: please report it.
