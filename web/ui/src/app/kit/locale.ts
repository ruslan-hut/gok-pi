import { Injectable, InjectionToken, Signal, signal } from '@angular/core';

/** GK_LOCALE is the BCP 47 locale every kit formatter uses; the app provides it. */
export const GK_LOCALE = new InjectionToken<Signal<string>>('GK_LOCALE', {
  providedIn: 'root',
  factory: () => signal('en-GB'),
});

/** KitLabels are the few words kit components print themselves. */
export interface KitLabels {
  empty: string;
  previous: string;
  next: string;
  /** "{from}–{to} of {total}" */
  range: string;
  menu: string;
  justNow: string;
  start: string;
  end: string;
}

export const DEFAULT_KIT_LABELS: KitLabels = {
  empty: 'Nothing to show',
  previous: 'Previous page',
  next: 'Next page',
  range: '{from}–{to} of {total}',
  menu: 'Menu',
  justNow: 'just now',
  start: 'Start',
  end: 'End',
};

export const GK_LABELS = new InjectionToken<Signal<KitLabels>>('GK_LABELS', {
  providedIn: 'root',
  factory: () => signal(DEFAULT_KIT_LABELS),
});

/** Now ticks every 15 s so relative times stay fresh without per-component timers. */
@Injectable({ providedIn: 'root' })
export class Now {
  private readonly value = signal(Date.now());
  readonly now = this.value.asReadonly();

  constructor() {
    setInterval(() => this.value.set(Date.now()), 15_000);
  }
}
