class Item {
  run() {}
}

function replacement() {}

export class Box {
  private item = new Item();

  update() {
    this.item.run = replacement;
    this.item.run();
  }

  reset() {
    this.item.run = replacement;
    this.item = new Item();
    this.item.run();
  }
}
