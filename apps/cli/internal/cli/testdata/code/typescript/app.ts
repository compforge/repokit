import { run as execute } from "./tasks";
import { run } from "./other";

export function dispatch() {
  execute();
  execute();
}

export function unrelated() { run(); }
