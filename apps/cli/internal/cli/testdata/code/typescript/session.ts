function start() {}
function finish() {}

export class Session {
  constructor() { start(); }
  #close = () => finish();
  dispose() { this.#close(); }
}
