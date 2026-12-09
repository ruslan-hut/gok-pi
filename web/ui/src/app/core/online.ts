import { Injectable, signal } from '@angular/core';

/** BrowserOnline tracks navigator.onLine. */
@Injectable({ providedIn: 'root' })
export class BrowserOnline {
  readonly online = signal(navigator.onLine);

  constructor() {
    addEventListener('online', () => this.online.set(true));
    addEventListener('offline', () => this.online.set(false));
  }
}
