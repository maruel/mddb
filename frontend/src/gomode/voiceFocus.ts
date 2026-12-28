// Applies host focus CAS versions and releases only the lease committed by its bound conversation.

import {
  FrontendVoiceContextConflict,
  type FrontendVoiceContextPublisher,
  type FrontendVoiceContextRelease,
} from "@gomodedev/gomode/web/FrontendVoiceTools";
import type { UpdateVoiceFocusRequest, UpdateVoiceFocusResponse } from "@sdk/types.gen";

// Bind workspace focus policy to one shared preparation-owned conversation.
export function createVoiceFocusPublisher(
  update: (request: UpdateVoiceFocusRequest, signal: AbortSignal) => Promise<UpdateVoiceFocusResponse>,
  sessionID: string,
  browserSelection: boolean,
  runRelease: FrontendVoiceContextRelease,
): FrontendVoiceContextPublisher {
  let version = 0;
  let published: number | null = null;
  // The newest publication, and the one still running, if any.
  let latest = 0;
  let running: number | null = null;
  // The version that a superseded publication committed while the newest one runs. The server's release also
  // drops the conversation's watched resources, so the newest publication replaces it when it commits, and
  // releases it only when it ends without committing.
  let orphan: number | null = null;
  const release = (committed: number) => {
    runRelease((signal) =>
      update({ "openai/session": sessionID, nodeId: "0", version: committed, release: true }, signal),
    );
  };
  return {
    async publish(nodeID, isCurrent, signal) {
      const publication = ++latest;
      running = publication;
      let committed = false;
      const current = () => isCurrent() && !signal.aborted;
      try {
        for (let attempt = 0; attempt < 4 && current(); attempt++) {
          const response = await update(
            { "openai/session": sessionID, nodeId: nodeID ?? "0", version, browserSelection },
            signal,
          );
          if (!current()) {
            // A transport may settle after cancellation. Clear only its committed
            // version; never adopt a stale reply into the current CAS state.
            if (response.applied) {
              if (publication !== latest && running === latest) orphan = Math.max(orphan ?? 0, response.version);
              else release(response.version);
            }
            return;
          }
          version = response.version;
          if (response.applied) {
            committed = true;
            orphan = null;
            published = nodeID === null && !browserSelection ? null : response.version;
            return;
          }
        }
        if (current()) throw new FrontendVoiceContextConflict();
      } finally {
        if (publication === latest) {
          running = null;
          if (!committed && orphan !== null) release(orphan);
          orphan = null;
        }
      }
    },
    dispose() {
      if (published !== null) release(published);
      published = null;
    },
  };
}
