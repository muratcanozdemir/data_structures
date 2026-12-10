// One round of synchronisation between a replica and a server.

const batch = 2000;

// known.clock is what the server said it had last time. It is only a hint: if
// it is wrong, the server ignores what it has and says again what it lacks.
export async function sync(replica, known, url) {
  const response = await fetch(url, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ clock: replica.clock, ops: replica.since(known.clock).slice(0, batch) }),
    signal: AbortSignal.timeout(5000),
  });
  if (!response.ok) throw new Error(await response.text());
  const answer = await response.json();
  known.clock = answer.clock;
  return replica.receive(answer.ops);
}
