import { useEffect, useState } from "react";
import { useSearchParams } from "react-router-dom";

/**
 * Reads one-shot query parameters that the backend appends when it redirects back
 * from a provider flow, then removes them from the URL so a reload or a shared link
 * does not repeat the message.
 */
export function useFlash<K extends string>(keys: readonly K[]): Partial<Record<K, string>> {
  const [params, setParams] = useSearchParams();
  const [flash] = useState(() => {
    const found: Partial<Record<K, string>> = {};
    for (const key of keys) {
      const value = params.get(key);
      if (value !== null) found[key] = value;
    }
    return found;
  });

  useEffect(() => {
    if (!keys.some((key) => params.has(key))) return;
    const next = new URLSearchParams(params);
    for (const key of keys) next.delete(key);
    setParams(next, { replace: true });
  }, [keys, params, setParams]);

  return flash;
}
