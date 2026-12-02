package nav

func inspect()              {}
func withCallback(f func()) { f() }

func run() {
	inspect()
	withCallback(func() { inspect() })
}
