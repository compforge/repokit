import { run as execute } from "./tasks";
import { run } from "./other";
import { Session } from "./session";
export function dispatch() {
  execute();
  execute();
}

export function unrelated() { run(); }

export function connect() { return new Session(); }
