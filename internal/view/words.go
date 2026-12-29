package view

import (
	"fmt"
	"time"
)

// Result turns the cause of package sched into the word for people. Only a job that was given back has an exit code that says
// something, and only when it had started. A cause that is not known stays as it is.
func Result(cause string, started bool, exit *int64) string {
	switch {
	case cause != ResultReleased || !started || exit == nil:
		return cause
	case *exit == 0:
		return ResultFinished
	}
	return ResultFailed
}

// DriveKind writes the kind of a drive for people.
func DriveKind(kind string) string {
	switch kind {
	case DriveNVMe:
		return "NVMe"
	case DriveSSD:
		return "SSD"
	case DriveHDD:
		return "HDD"
	}
	return "kind not known"
}

// Ago writes how long something lasts or how long ago it was, never more than it was: 8 s, 14 min, 2 h 05.
func Ago(d time.Duration) string {
	d = max(d, 0)
	switch minutes := int64(d / time.Minute); {
	case minutes == 0:
		return fmt.Sprintf("%d s", d/time.Second)
	case minutes < 60:
		return fmt.Sprintf("%d min", minutes)
	default:
		return fmt.Sprintf("%d h %02d", minutes/60, minutes%60)
	}
}

// Lasts writes how long something was waited for, without rounding: 5 s, 90 s, 3 min.
func Lasts(d time.Duration) string {
	switch {
	case d >= time.Hour && d%time.Hour == 0:
		return fmt.Sprintf("%d h", d/time.Hour)
	case d >= time.Minute && d%time.Minute == 0:
		return fmt.Sprintf("%d min", d/time.Minute)
	}
	return fmt.Sprintf("%g s", d.Seconds())
}

// Threads writes thousandths of a thread as threads, always with one digit after the point: 7.5, 8.0.
func Threads(milli int64) string { return tenths(milli, 1000) }

// GiB writes bytes in GiB, always with one digit after the point: 12.0.
func GiB(bytes int64) string { return tenths(bytes, 1<<30) }

// tenths rounds in whole numbers, so a half always goes away from zero and nothing is written as -0.0.
func tenths(n, unit int64) string {
	whole, rest := n/unit, n%unit
	sign := ""
	if n < 0 {
		sign, whole, rest = "-", -whole, -rest
	}
	t := (rest*10 + unit/2) / unit
	whole, t = whole+t/10, t%10
	if whole == 0 && t == 0 {
		sign = ""
	}
	return fmt.Sprintf("%s%d.%d", sign, whole, t)
}
