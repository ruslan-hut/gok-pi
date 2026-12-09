import { Pipe, PipeTransform } from '@angular/core';
import { BadgeStatus } from '../../kit';

/** isSevere: major, and alarms whose vendor table gives no level (every cabinet alarm). */
export function isSevere(level: string | undefined): boolean {
  return !level || level === 'major';
}

/** AlarmLevelPipe turns a vendor alarm level into its translation key. */
@Pipe({ name: 'alarmLevel' })
export class AlarmLevelPipe implements PipeTransform {
  transform(level: string | undefined): string {
    return `alarm.level.${level || 'none'}`;
  }
}

/** AlarmStatusPipe turns a vendor alarm level into its badge colour. */
@Pipe({ name: 'alarmStatus' })
export class AlarmStatusPipe implements PipeTransform {
  transform(level: string | undefined): BadgeStatus {
    return isSevere(level) ? 'fault' : level === 'minor' ? 'warning' : 'offline';
  }
}
