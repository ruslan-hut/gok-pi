import { ChangeDetectionStrategy, Component } from '@angular/core';

@Component({
  selector: 'gk-monitor',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `<p>monitor</p>`,
})
export class MonitorPage {}
