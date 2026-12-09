import { Injectable, inject } from '@angular/core';
import { MatSnackBar } from '@angular/material/snack-bar';
import { TranslateService } from '@ngx-translate/core';
import { ApiError } from './api';

/**
 * Notify shows short-lived messages (command sent, saved, agent disconnected)
 * as a snackbar. Pass an i18n key or plain text; errors stay until dismissed.
 */
@Injectable({ providedIn: 'root' })
export class Notify {
  private readonly snack = inject(MatSnackBar);
  private readonly translate = inject(TranslateService);

  info(keyOrText: string, params?: Record<string, unknown>): void {
    const text = this.translate.instant(keyOrText, params) as string;
    this.snack.open(text, undefined, { duration: 4000 });
  }

  error(err: unknown, fallbackKey = 'errors.generic'): void {
    const text = this.errorText(err, fallbackKey);
    this.snack.open(text, this.translate.instant('common.dismiss') as string, {
      duration: 10000,
      panelClass: 'error',
    });
  }

  /** errorText turns an error into a translated line for inline display. */
  errorText(err: unknown, fallbackKey = 'errors.generic'): string {
    if (err instanceof ApiError && err.key) {
      const text = this.translate.instant(err.key) as string;
      // A fallback for a failed response names the status; 401 and offline explain themselves.
      return err.status > 0 && err.status !== 401 ? `${text} (HTTP ${err.status})` : text;
    }
    if (err instanceof Error && err.message) return this.translate.instant(err.message) as string;
    return this.translate.instant(fallbackKey) as string;
  }
}
