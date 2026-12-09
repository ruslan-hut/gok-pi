import { inject } from '@angular/core';
import { CanDeactivateFn } from '@angular/router';
import { TranslateService } from '@ngx-translate/core';
import { Confirm } from '../../core/confirm';

/** HasUnsavedChanges is implemented by pages that hold a draft. */
export interface HasUnsavedChanges {
  hasUnsavedChanges(): boolean;
}

/**
 * unsavedChangesGuard asks before leaving a page with an unsaved draft. Moving
 * between config sections reuses the page, so it keeps the draft unasked.
 */
export const unsavedChangesGuard: CanDeactivateFn<HasUnsavedChanges> = (component) => {
  if (!component?.hasUnsavedChanges()) return true;
  const t = inject(TranslateService);
  return inject(Confirm).ask({
    title: t.instant('device.unsavedTitle'),
    message: t.instant('device.unsavedMessage'),
    confirm: t.instant('device.discard'),
    cancel: t.instant('common.cancel'),
    danger: true,
  });
};
