import { Component, type ReactNode } from "react";
import { Note } from "./ui";

/** Shows a message in place of a part that fails to render, so that the rest of
 * the app, and any text being edited, stays. It tries again when `of`, what the
 * part shows, changes. */
export class ErrorBoundary extends Component<{ children: ReactNode; hint?: string; of?: unknown }, { failed?: string }> {
  state: { failed?: string } = {};

  componentDidUpdate(before: { of?: unknown }) {
    // Not a new key: that would remount the part, losing focus, on every change.
    if (before.of !== this.props.of && this.state.failed !== undefined) this.setState({ failed: undefined });
  }

  static getDerivedStateFromError(error: unknown) {
    return { failed: error instanceof Error ? error.message : String(error) };
  }

  render() {
    if (this.state.failed === undefined) return this.props.children;
    return (
      <section className="card grow" role="alert">
        <Note kind="bad" icon="warn">This part of the page could not be shown: {this.state.failed}. {this.props.hint}</Note>
      </section>
    );
  }
}
