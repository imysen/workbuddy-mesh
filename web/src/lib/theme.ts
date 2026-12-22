import {useEffect, useState} from 'react';

export type ThemeMode = 'system' | 'light' | 'dark';

const STORAGE_KEY = 'mesh:theme';
const ORDER: ThemeMode[] = ['system', 'light', 'dark'];

function readTheme(): ThemeMode {
  try {
    const raw = localStorage.getItem(STORAGE_KEY);
    if (raw === 'system' || raw === 'light' || raw === 'dark') return raw;
  } catch {
    /* private browsing */
  }
  return 'system';
}

function resolveTheme(mode: ThemeMode, prefersDark: boolean): 'dark' | 'light' {
  if (mode === 'system') return prefersDark ? 'dark' : 'light';
  return mode;
}

export function useTheme() {
  const [mode, setMode] = useState<ThemeMode>(readTheme);

  useEffect(() => {
    const onSync = () => setMode(readTheme());
    window.addEventListener('mesh:theme', onSync);
    const mq = window.matchMedia('(prefers-color-scheme: dark)');
    const apply = () => {
      document.documentElement.dataset.theme = resolveTheme(mode, mq.matches);
    };
    apply();
    mq.addEventListener('change', apply);
    return () => {
      mq.removeEventListener('change', apply);
      window.removeEventListener('mesh:theme', onSync);
    };
  }, [mode]);

  function cycle() {
    const next = ORDER[(ORDER.indexOf(mode) + 1) % ORDER.length] ?? 'dark';
    try {
      localStorage.setItem(STORAGE_KEY, next);
    } catch {
      /* private browsing */
    }
    setMode(next);
    window.dispatchEvent(new Event('mesh:theme'));
  }

  const label = mode === 'system' ? '跟随系统' : mode === 'light' ? '浅色' : '深色';
  return {mode, label, cycle};
}
