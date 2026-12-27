// Reads the error code that a server redirect puts in the error query parameter, and strips it from the URL.

import { onMount } from "solid-js";
import { useSearchParams } from "@solidjs/router";

/**
 * Query parameter that carries the ErrorCode of a failed browser navigation, such as an OAuth sign-in, an
 * account link, or an email verification link, to the page that reports it. The server sets it in
 * backend/internal/server/handlers/errors.go.
 */
export const NAVIGATION_ERROR_PARAM = "error";

/**
 * Returns the ErrorCode in the current URL's error parameter when the calling page mounts, or null, and
 * removes the parameter so a reload does not repeat the error. Call it once per page and pass the code to
 * the components that show it; errorMessage translates it.
 */
export function useNavigationError(): string | null {
  const [params, setParams] = useSearchParams<{ [NAVIGATION_ERROR_PARAM]?: string }>();
  const code = params[NAVIGATION_ERROR_PARAM];
  onMount(() => {
    if (code !== undefined) setParams({ [NAVIGATION_ERROR_PARAM]: undefined }, { replace: true });
  });
  return typeof code === "string" && code !== "" ? code : null;
}
