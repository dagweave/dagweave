// What a failed request says when the server sent no message of its own. A dialog shows this
// text, so it names what to do and never the status line ("404 Not Found").
export function statusSentence(status: number): string {
  if (status === 401) return "You are signed out. Sign in again.";
  if (status === 403) return "You don't have permission to do that. Ask an admin of this team.";
  if (status === 404) return "This isn't available on this instance.";
  if (status === 409) return "That conflicts with a change made elsewhere. Reload and try again.";
  if (status === 429) return "Too many requests. Wait a moment and try again.";
  if (status >= 500) return "The server hit a problem. Try again in a moment.";
  return "That didn't work. Check what you entered and try again.";
}
