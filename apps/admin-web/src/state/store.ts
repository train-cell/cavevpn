import { useCallback, useRef, useSyncExternalStore } from "react";

export interface Store<T> {
  get(): T;
  set(patch: Partial<T>): void;
  subscribe(listener: () => void): () => void;
}

export function createStore<T extends object>(initial: T): Store<T> {
  let state = initial;
  const listeners = new Set<() => void>();
  return {
    get: () => state,
    set(patch) {
      if ((Object.keys(patch) as (keyof T)[]).every((key) => Object.is(state[key], patch[key]))) return;
      state = { ...state, ...patch };
      for (const listener of [...listeners]) listener();
    },
    subscribe(listener) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
  };
}

/** Renders again only when the selected value is another one. */
export function useStore<T extends object, S>(store: Store<T>, select: (state: T) => S): S {
  const chosen = useRef(select);
  chosen.current = select;
  return useSyncExternalStore(
    store.subscribe,
    useCallback(() => chosen.current(store.get()), [store]),
  );
}
