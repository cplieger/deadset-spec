import { open } from "../target/lib.js";

// The declared consumer calls one of the target's two exports.
if (open() === "") {
  throw new Error("the target returned an empty string");
}
