import { Injectable, effect, signal } from '@angular/core';

export type ThemeMode = 'light' | 'dark';

const STORAGE_KEY = 'gok-pi-theme';
const THEME_COLOR: Record<ThemeMode, string> = { light: '#f4f6f9', dark: '#0d1117' };

function systemTheme(): ThemeMode {
  return window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light';
}

/** Theme follows the system until the user picks one; the choice is remembered. */
@Injectable({ providedIn: 'root' })
export class Theme {
  private readonly value = signal<ThemeMode>(this.initial());
  readonly mode = this.value.asReadonly();

  constructor() {
    effect(() => {
      const mode = this.value();
      document.documentElement.classList.toggle('dark-theme', mode === 'dark');
      document.querySelector('meta[name="theme-color"]')?.setAttribute('content', THEME_COLOR[mode]);
    });
    window.matchMedia('(prefers-color-scheme: dark)').addEventListener('change', (e) => {
      if (!localStorage.getItem(STORAGE_KEY)) this.value.set(e.matches ? 'dark' : 'light');
    });
  }

  toggle(): void {
    const next: ThemeMode = this.value() === 'dark' ? 'light' : 'dark';
    localStorage.setItem(STORAGE_KEY, next);
    this.value.set(next);
  }

  private initial(): ThemeMode {
    const stored = localStorage.getItem(STORAGE_KEY);
    return stored === 'light' || stored === 'dark' ? stored : systemTheme();
  }
}
