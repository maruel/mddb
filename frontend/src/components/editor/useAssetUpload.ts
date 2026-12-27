// Hook for uploading assets to a node via multipart form data.

import { ErrorCodePayloadTooLarge, type ErrorResponse, type UploadNodeAssetResponse } from "@sdk/types.gen";
import { useI18n } from "../../i18n";
import { LocalizedError } from "../../i18n/errors";
import { APIError, localWriteHeaders } from "../../useApi";

// Client-side limits for quick feedback. Backend enforces these authoritatively.
const MAX_FILE_SIZE = 10 * 1024 * 1024; // 10MB

const ALLOWED_MIME_TYPES = new Set([
  "image/png",
  "image/jpeg",
  "image/gif",
  "image/webp",
  "image/svg+xml",
  "image/avif",
  "application/pdf",
]);

export interface UploadResult {
  name: string;
  mimeType: string;
  url: string;
}

export interface UseAssetUploadOptions {
  wsId: string;
  nodeId: string;
  sessionID?: string;
}

export interface UseAssetUploadReturn {
  /** Uploads file, or throws why it could not, for errorMessage. */
  uploadFile: (file: File) => Promise<UploadResult>;
}

export function useAssetUpload(options: UseAssetUploadOptions): UseAssetUploadReturn {
  const { t } = useI18n();

  const uploadFile = async (file: File): Promise<UploadResult> => {
    if (file.size > MAX_FILE_SIZE) {
      throw new APIError(413, ErrorCodePayloadTooLarge, { max_bytes: MAX_FILE_SIZE });
    }
    if (!ALLOWED_MIME_TYPES.has(file.type)) {
      throw new LocalizedError(t("editor.unsupportedFileType", { name: file.name }));
    }

    const formData = new FormData();
    formData.append("file", file);

    const response = await fetch(`/api/mddb/v1/workspaces/${options.wsId}/nodes/${options.nodeId}/assets`, {
      method: "POST",
      headers: localWriteHeaders(options.sessionID ? { "X-MDDB-Session": options.sessionID } : undefined),
      credentials: "same-origin",
      body: formData,
    });

    if (!response.ok) {
      // Decode the error model as the generated clients do; a body that is not one keeps its status.
      let body: Partial<ErrorResponse> | null = null;
      try {
        body = (await response.json()) as Partial<ErrorResponse>;
      } catch {
        // Not JSON.
      }
      throw new APIError(
        response.status,
        body?.error?.code ?? "UNKNOWN",
        body?.details,
        response.headers.get("Retry-After"),
        response.headers.get("X-Request-ID"),
      );
    }

    const result = (await response.json()) as UploadNodeAssetResponse;
    return {
      name: result.name,
      mimeType: result.mime_type,
      url: result.url,
    };
  };

  return {
    uploadFile,
  };
}

/** Check if a MIME type represents an image */
export function isImageMimeType(mimeType: string): boolean {
  return mimeType.startsWith("image/");
}
