class Clock { tick() {} }
class Gauge { tick() {} }

function poll(c: Clock) { c.tick(); }
function sample(g: Gauge) { g.tick(); }
