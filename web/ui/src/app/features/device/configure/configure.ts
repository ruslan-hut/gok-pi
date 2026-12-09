import { ChangeDetectionStrategy, Component, inject } from '@angular/core';
import { DeviceContext } from '../device-context';
import { HasUnsavedChanges } from '../unsaved-guard';

@Component({
  selector: 'gk-configure',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `<p>configure</p>`,
})
export class ConfigurePage implements HasUnsavedChanges {
  private readonly ctx = inject(DeviceContext);
  hasUnsavedChanges(): boolean {
    return this.ctx.dirty();
  }
}
