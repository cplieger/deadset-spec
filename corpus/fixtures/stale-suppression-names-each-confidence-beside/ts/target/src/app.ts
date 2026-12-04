// deadset:ignore DS1002 -- Named under the wrong code.
export function testOnly(): void {}

// deadset:ignore DS1401 -- Named under a part code.
function unreached(): void {}

/** @deprecated nothing calls it. */
// deadset:ignore DS1401 -- Named under a part code.
function retired(): void {}

export function use(): void {
  const b = new Broken();
  void b;
}

class Broken {
  // deadset:ignore DS1002 -- Named under the wrong code.
  spare(): number {
    return missing();
  }
}

// deadset:ignore DS1002,DS1401 -- Kept for a later caller.
function claimed(): void {}

// deadset:ignore DS1401 -- Named under a part code.
function entered(): void {}

// deadset:ignore DS1401 -- Named under a part code.
function recorded(): void {}
