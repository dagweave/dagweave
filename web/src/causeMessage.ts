// A node's message often already opens with the node's own name ("unit-tests: exit 1"), and
// the screens put the name in front of the message. Drop the repeat so it is said once.
export function causeMessage(node: string | undefined, message: string | undefined): string {
  const msg = message ?? "";
  if (node && msg.startsWith(`${node}:`)) return msg.slice(node.length + 1).trimStart();
  return msg;
}
