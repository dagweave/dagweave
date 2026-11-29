import { createContext } from "react";

// True inside a panel that shows settings nobody may change.
export const ReadOnlyContext = createContext(false);
