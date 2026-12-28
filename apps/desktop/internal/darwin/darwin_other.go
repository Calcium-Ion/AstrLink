//go:build !darwin

package darwin

import "time"

// FrontmostOtherApp reports no app outside macOS.
func FrontmostOtherApp() int { return 0 }

func IsKeyWindow(uintptr) bool { return false }

// ReturnForeground hands nothing back outside macOS.
func ReturnForeground(pid int) bool { return false }

// AnimateFrame animates nothing outside macOS.
func AnimateFrame(nsWindow uintptr, shiftX, width float64, duration time.Duration) bool { return false }
