import { useState } from "react";
import { api } from "./api";
import { ConfirmPassword } from "./ui";

/**
 * Rename and delete for a saved plan or template. Both ask for the password;
 * the earlier versions are kept, and a deleted file stays among them.
 */
export function FileActions({ route, what, id, hash, disabled, onDone }: {
  route: "plans" | "templates"; what: string; id: string; hash?: string; disabled?: boolean;
  /** Called with the new file name, or "" after a delete. */
  onDone: (id: string) => void;
}) {
  const [asking, setAsking] = useState<"rename" | "delete">();
  const [to, setTo] = useState(id);
  const why = disabled ? `Save or revert your changes first` : undefined;
  return (
    <>
      <button type="button" className="link" disabled={disabled} title={why} onClick={() => { setTo(id); setAsking("rename"); }}>Rename</button>
      <button type="button" className="link danger" disabled={disabled} title={why} onClick={() => setAsking("delete")}>Delete</button>
      {asking === "rename" && (
        <ConfirmPassword title={`Rename ${id}.yaml?`} confirm={`Rename ${what}`} onClose={() => setAsking(undefined)}
          description={`The ${what} keeps its content and earlier versions under the new file name.`}
          onConfirm={async (password) => {
            await api("POST", `/${route}/${id}/rename`, { to, password });
            onDone(to);
          }}>
          <label className="field">New file name
            <input className="mono" required pattern="[a-z0-9][a-z0-9\-]{0,63}" title="Lower-case letters, digits and dashes"
              value={to} onChange={(e) => setTo(e.target.value)} />
          </label>
        </ConfirmPassword>
      )}
      {asking === "delete" && (
        <ConfirmPassword danger title={`Delete ${id}.yaml?`} confirm={`Delete ${what}`} onClose={() => setAsking(undefined)}
          description={`The ${what} disappears from the panel${route === "plans" ? " and can no longer run" : ""}. Its content is kept among the earlier versions of ${id}.yaml, so saving a new ${what} of that name can bring it back.`}
          onConfirm={async (password) => {
            await api("POST", `/${route}/${id}/delete`, { hash, password });
            onDone("");
          }} />
      )}
    </>
  );
}
