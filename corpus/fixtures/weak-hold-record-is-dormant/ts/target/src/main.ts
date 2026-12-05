interface Writer {
  write(text: string): number;
}

interface Reader {
  read(): string;
}

class Handler {
  // deadset:ignore DS1003 -- Looked up by name.
  ping(): number {
    return 1;
  }
  pong(): number {
    return 2;
  }
  peek(): number {
    return 3;
  }
  // deadset:ignore DS1003 -- Kept for a later caller.
  spare(): number {
    return 4;
  }
  // deadset:ignore DS1003 -- Looked up by name.
  used(): number {
    return 5;
  }
  // deadset:ignore DS1401 -- Looked up by name.
  wrong(): number {
    return 6;
  }
  // deadset:ignore DS1003 -- Looked up by name.
  twice(): number {
    return 7;
  }
}

class Sink implements Writer {
  // deadset:ignore DS1003 -- Looked up by name.
  write(text: string): number {
    return text.length;
  }
}

class Source implements Reader {
  // deadset:ignore DS1003 -- Read through Reader.
  read(): string {
    return "x";
  }
}

const handler = new Handler();
const names = [handler["ping"], handler["pong"], handler["peek"], handler["used"], handler["wrong"], handler["twice"]];
const writer: Writer = new Sink();
const reader: Reader = new Source();
export const out = [names.length, handler.used(), writer.write(reader.read()), new Sink()["write"]];

class Extra {
  // deadset:ignore DS1005 -- Looked up by name.
  enumed(): number {
    return 8;
  }
  // deadset:ignore DS1201 -- Looked up by name.
  faced(): number {
    return 9;
  }
  // deadset:ignore DS1001 -- Looked up by name.
  sibling(): number {
    return 10;
  }
}

const extra = new Extra();
export const more = [extra["enumed"], extra["faced"], extra["sibling"]];
