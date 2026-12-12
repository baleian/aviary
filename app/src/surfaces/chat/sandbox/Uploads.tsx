import { Confirm } from "../../../ui/Confirm.tsx";
import { Dot } from "../../../ui/Dot.tsx";
import type { Uploads } from "./uploads.ts";
import styles from "./Uploads.module.css";

// How the uploads are, under the files: how far one is, with what stops
// it, or what of it was not uploaded, with what tries that again. And what
// asks before files replace what a directory has.
export function Uploading({ uploads }: { uploads: Uploads }) {
  const { sending, replacing } = uploads;
  return (
    <>
      {sending && (
        <p className={styles.sending} role="status">
          {sending.over ? (
            <>
              <span title={sending.failed[0]?.why}>
                {sending.failed.length === 1
                  ? `${sending.failed[0]!.picked.path} was not uploaded`
                  : `${sending.failed.length} files were not uploaded`}
                : {sending.failed[0]?.why}
              </span>
              <button
                type="button"
                onClick={() =>
                  void uploads.send(
                    sending.directory,
                    sending.failed.map(({ picked }) => picked),
                  )
                }
              >
                Try again
              </button>
              <button type="button" onClick={uploads.dismiss}>
                Dismiss
              </button>
            </>
          ) : (
            <>
              <Dot state="running" silent />
              <span>
                Uploading {Math.min(sending.done + 1, sending.total)} of{" "}
                {sending.total}
              </span>
              <button type="button" onClick={uploads.stop}>
                Cancel
              </button>
            </>
          )}
        </p>
      )}
      <Confirm
        open={uploads.replaces}
        onClose={uploads.unask}
        title={
          replacing?.names.length === 1
            ? `Replace “${replacing.names[0]}”?`
            : `Replace ${replacing?.names.length} that are there?`
        }
        action="Replace"
        failed="Not uploaded"
        onConfirm={async () => {
          if (replacing)
            void uploads.send(replacing.directory, replacing.files);
        }}
      >
        {replacing?.names.length === 1
          ? "The upload has what the directory has already."
          : `The directory has ${replacing?.names.slice(0, 3).join(", ")}${(replacing?.names.length ?? 0) > 3 ? " and more" : ""} already.`}
      </Confirm>
    </>
  );
}
