import { ChangeDetectionStrategy, Component, input } from '@angular/core';

export interface ExtraField {
  key: string;
  value: string;
}

/** Los campos de extra por orden alfabético: los textos tal cual, salvo el vacío, y lo demás en JSON. */
export function extraFields(raw: unknown): ExtraField[] {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) {
    return [];
  }
  return Object.entries(raw)
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([key, v]) => ({
      key,
      value: typeof v === 'string' && v ? v : JSON.stringify(v, null, 2),
    }));
}

@Component({
  selector: 'app-extra-data',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `
    <dl class="extra">
      @for (f of fields(); track f.key) {
        <div class="extra__row">
          <dt class="extra__key">{{ f.key }}</dt>
          <dd class="extra__value">{{ f.value }}</dd>
        </div>
      }
    </dl>
  `,
  styles: `
    .extra {
      margin: 0;
      overflow: hidden;
      border: 1px solid var(--border);
      border-radius: var(--radius-md);
    }
    .extra__row {
      display: grid;
      grid-template-columns: 14rem minmax(0, 1fr);
      gap: 0.75rem;
      align-items: baseline;
      padding: 0.45rem 0.75rem;
      font-size: 0.78rem;
    }
    .extra__row + .extra__row {
      border-top: 1px solid var(--border);
    }
    .extra__key {
      color: var(--text-muted);
      font-weight: 500;
      overflow-wrap: anywhere;
    }
    .extra__value {
      max-height: 20rem;
      margin: 0;
      overflow-y: auto;
      font-family: var(--font-mono);
      font-size: 0.74rem;
      line-height: 1.55;
      white-space: pre-wrap;
      overflow-wrap: anywhere;
    }
    @media (max-width: 768px) {
      .extra__row {
        grid-template-columns: minmax(0, 1fr);
        gap: 0.2rem;
      }
    }
  `,
})
export class ExtraData {
  readonly fields = input.required<ExtraField[]>();
}
