// What a screen says when the list it wanted did not arrive, so it has nothing
// to show and no right to say the thing is empty. Kept in one place so the copies
// cannot drift apart.
//
// repoLoadFailedNotice in gitAccountNotice.ts is not built from this: it says
// whose side the failure is on.

export function unreadNotice(subject: string, notThis: string, retry: string): string {
	return (
		`Couldn't load ${subject}. ` +
		`That's a loading error, not ${notThis}. ${retry}`
	);
}
