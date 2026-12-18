package journal

import "golang.org/x/sys/windows"

func IsElevatedForTest() bool { return windows.GetCurrentProcessToken().IsElevated() }
