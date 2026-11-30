package nav

type Clock struct{}
type Gauge struct{}

func (Clock) Tick() {}
func (Gauge) Tick() {}

func poll(c Clock)   { c.Tick() }
func sample(g Gauge) { g.Tick() }
