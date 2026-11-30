class Clock:
    def tick(self):
        pass

class Gauge:
    def tick(self):
        pass

def poll(c: Clock):
    c.tick()

def sample(g: Gauge):
    g.tick()
