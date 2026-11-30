package nav

import (
	"example.org/nav/other"
	jobs "example.org/nav/tasks"
)

func dispatch() {
	jobs.Run()
	jobs.Run()
}

func unrelated() { other.Run() }
