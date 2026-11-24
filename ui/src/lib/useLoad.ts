import { useCallback, useEffect, useRef, useState } from "react";
import { errorMessage } from "../api/client";

export interface Loaded<T> {
  data: T | undefined;
  error: string | undefined;
  /** True until the first load settles. Polling refreshes do not set it again. */
  loading: boolean;
  reload: () => Promise<void>;
}

/**
 * Loads data when `key` changes and optionally refreshes it on an interval.
 * Data from a previous key is dropped; data from a previous poll is kept while refreshing.
 */
export function useLoad<T>(key: string, load: () => Promise<T>, pollMs?: number): Loaded<T> {
  const [state, setState] = useState<{ key: string; data?: T; error?: string; settled: boolean }>({
    key,
    settled: false,
  });
  const loadRef = useRef(load);
  loadRef.current = load;
  const keyRef = useRef(key);
  keyRef.current = key;

  const run = useCallback(async (forKey: string) => {
    try {
      const data = await loadRef.current();
      if (keyRef.current === forKey) setState({ key: forKey, data, settled: true });
    } catch (err) {
      if (keyRef.current === forKey) {
        setState((prev) => ({
          key: forKey,
          data: prev.key === forKey ? prev.data : undefined,
          error: errorMessage(err),
          settled: true,
        }));
      }
    }
  }, []);

  useEffect(() => {
    void run(key);
    if (!pollMs) return;
    const timer = window.setInterval(() => {
      if (!document.hidden) void run(key);
    }, pollMs);
    return () => window.clearInterval(timer);
  }, [key, pollMs, run]);

  const current = state.key === key ? state : { key, settled: false, data: undefined, error: undefined };
  const reload = useCallback(() => run(keyRef.current), [run]);
  return { data: current.data, error: current.error, loading: !current.settled, reload };
}
