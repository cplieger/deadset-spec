// run calls the function it is handed, which may count its parameters.
function run(fn) {
  return fn(1, 2);
}

// deadset:ignore DS1002 -- Kept for a later caller.
function pair(first, second, third = 0, fourth) {
  return first + third;
}

console.log(run(pair));
