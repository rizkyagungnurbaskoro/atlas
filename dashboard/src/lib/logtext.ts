// Log output is untrusted. Strip ANSI escape sequences and control
// characters other than newline and tab before rendering as text,
// including bidirectional overrides that could disguise content.
const ANSI = new RegExp(
  [
    "\\u001b\\[[0-?]*[ -\\/]*[@-~]", // CSI
    "\\u001b\\][^\\u0007\\u001b]*(?:\\u0007|\\u001b\\\\)", // OSC
    "\\u001b[@-Z\\\\-_]", // other two-byte escapes
  ].join("|"),
  "g",
);
const CONTROL = new RegExp("[\\u0000-\\u0008\\u000b-\\u001f\\u007f-\\u009f\\u2028\\u2029\\u202a-\\u202e\\u2066-\\u2069]", "g");

export function sanitizeLogText(s: string): string {
  return s.replace(/\r\n/g, "\n").replace(ANSI, "").replace(CONTROL, "");
}
