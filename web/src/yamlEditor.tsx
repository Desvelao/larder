/** A plain YAML textarea with line numbers. */
export function YamlEditor({ label, title, status, valid, badLines, text, onChange }: {
  label: string; title: string; status: string; valid?: boolean; badLines: Set<number | undefined>;
  text: string; onChange: (text: string) => void;
}) {
  const lines = text.split("\n");
  return (
    <section className="editor grow" aria-label={label}>
      <div className="bar-top">
        <span className="mono">{title}</span>
        <span id="yaml-keys" className="small">Tab indents · press Esc, then Tab, to leave the editor</span>
        <span style={{ color: valid === undefined ? undefined : valid ? "#8fd3c8" : "#f2a49c" }}>{status}</span>
      </div>
      <div className="code">
        <div className="gutter" aria-hidden="true">{lines.map((_, i) => <div key={i} className={badLines.has(i + 1) ? "bad" : ""}>{i + 1}</div>)}</div>
        <label htmlFor="yaml" className="sr">{label}</label>
        <textarea id="yaml" spellCheck={false} wrap="off" value={text} rows={lines.length + 1} aria-describedby="yaml-keys"
          onChange={(e) => onChange(e.target.value)}
          onKeyDown={(e) => {
            // Tab indents; Escape then Tab leaves the editor.
            if (e.key === "Escape") e.currentTarget.dataset.leave = "1";
            else if (e.key === "Tab" && !e.shiftKey && !e.currentTarget.dataset.leave) {
              e.preventDefault();
              document.execCommand("insertText", false, "  ");
            } else delete e.currentTarget.dataset.leave;
          }} />
      </div>
    </section>
  );
}
