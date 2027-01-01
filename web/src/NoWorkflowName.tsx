import { noNameWords } from "./runWords";

// A workflow there is nothing to open for. A long name is cut before "(deleted)", never after it.
export function NoWorkflowName({ source, deletedName, id }: { source?: string; deletedName?: string; id?: string }) {
  if (!deletedName)
    return (
      <span className="runs-noname">
        {noNameWords(source)}
        {id && source !== "test" && ` #${id.slice(0, 8)}`}
      </span>
    );
  return (
    <span className="runs-noname" title={noNameWords(source, deletedName)}>
      <span className="runs-noname-cut">{deletedName}</span> (deleted)
    </span>
  );
}
