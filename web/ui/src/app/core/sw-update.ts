import { Injectable, inject, signal } from '@angular/core';
import { SwUpdate } from '@angular/service-worker';
import { filter } from 'rxjs';

/**
 * SwUpdates reports a new deployed version and reloads into it on request.
 * It also clears the caches of the old hand-written service worker, which the
 * Angular worker replaces on the same scope.
 */
@Injectable({ providedIn: 'root' })
export class SwUpdates {
  private readonly sw = inject(SwUpdate);
  readonly available = signal(false);

  constructor() {
    if (!this.sw.isEnabled) return;
    this.sw.versionUpdates
      .pipe(filter((e) => e.type === 'VERSION_READY'))
      .subscribe(() => this.available.set(true));
    setInterval(() => this.sw.checkForUpdate().catch(() => undefined), 30 * 60 * 1000);
    caches
      ?.keys()
      .then((names) => names.filter((n) => n.startsWith('gok-pi-')).forEach((n) => caches.delete(n)))
      .catch(() => undefined);
  }

  async apply(): Promise<void> {
    await this.sw.activateUpdate();
    location.reload();
  }
}
