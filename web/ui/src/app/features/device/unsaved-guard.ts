import { inject } from '@angular/core';
import { CanDeactivateFn } from '@angular/router';
import { TranslateService } from '@ngx-translate/core';
import { Auth } from '../../core/auth';
import { Confirm } from '../../core/confirm';

/** HasUnsavedChanges is implemented by pages that hold a draft. */
export interface HasUnsavedChanges {
  hasUnsavedChanges(): boolean;
  /** discardChanges drops the draft once the user agreed to leave without saving. */
  discardChanges(): void;
}

/**
 * unsavedChangesGuard asks before leaving a page with an unsaved draft. Moving
 * between config sections of the same device keeps the draft, so it does not
 * ask; a confirmed leave drops the draft, which outlives the page.
 */
export const unsavedChangesGuard: CanDeactivateFn<HasUnsavedChanges> = async (
  component,
  _route,
  current,
  next,
) => {
  if (!component?.hasUnsavedChanges()) return true;
  // With the session gone the draft cannot be saved anyway; it outlives the page.
  if (!inject(Auth).loggedIn()) return true;
  const section = /^(\/devices\/[^/]+\/config\/)/.exec(current.url)?.[1];
  if (section && next?.url.startsWith(section)) return true;
  const t = inject(TranslateService);
  const leave = await inject(Confirm).ask({
    title: t.instant('device.unsavedTitle'),
    message: t.instant('device.unsavedMessage'),
    confirm: t.instant('device.discard'),
    cancel: t.instant('common.cancel'),
    danger: true,
  });
  if (leave) component.discardChanges();
  return leave;
};
