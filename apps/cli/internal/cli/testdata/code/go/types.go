package nav

type Reader interface{ Read() }
type Stream interface {
	Reader
	Close()
}
type Record struct{ ID int }
type Wrapper struct{ Record }
