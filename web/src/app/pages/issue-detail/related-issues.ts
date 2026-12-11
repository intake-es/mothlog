import {
  ChangeDetectionStrategy,
  Component,
  computed,
  DestroyRef,
  effect,
  inject,
  input,
  output,
  signal,
  untracked,
} from '@angular/core';
import { RouterLink } from '@angular/router';
import { forkJoin, type Subscription } from 'rxjs';
import {
  Api,
  apiError,
  type Issue,
  type IssueStatus,
  type MergedFingerprint,
  mergeState,
  type RelatedIssues as Related,
  type RelatedIssue,
} from '../../core/api';
import { ago, fullDate, STATUS_BADGE, STATUS_LABEL, splitTitle } from '../../core/format';
import { I18n, plural } from '../../core/i18n';
import { ConfirmDialog } from '../../ui/confirm-dialog';
import { Icon } from '../../ui/icon';

interface Row {
  issue: RelatedIssue;
  type: string;
  message: string;
  together: string;
  last: string;
  lastTitle: string;
}

interface MergedRow {
  fp: MergedFingerprint;
  type: string;
  message: string;
  events: string;
  last: string;
  lastTitle: string;
}

/** Lo que se va a confirmar: fusionar un relacionado aquí o separar una huella. */
type Pending =
  | { kind: 'merge'; id: number; state: string }
  | { kind: 'split'; id: number; fingerprint: string };

/**
 * «Seen together with»: los errores con eventos en la misma traza y el mismo
 * span que este, para fusionarlos aquí, y las huellas ya fusionadas, para
 * separarlas.
 */
@Component({
  selector: 'app-related-issues',
  imports: [RouterLink, Icon, ConfirmDialog],
  changeDetection: ChangeDetectionStrategy.OnPush,
  templateUrl: './related-issues.html',
  styleUrl: './related-issues.css',
})
export class RelatedIssues {
  readonly issueId = input.required<number>();
  /** El estado de este error: si el del que se fusiona no coincide, queda abierto. */
  readonly status = input<IssueStatus>('open');
  /** Las releases en que se resolvió este error, que también tienen que coincidir. */
  readonly resolvedIn = input<string | null | undefined>(null);
  readonly fixedIn = input<string | null | undefined>(null);
  /** Cambia cuando el detalle cambia, para volver a pedirlos. */
  readonly version = input(0);
  /** Tras fusionar o separar: el detalle y el historial ya no valen. */
  readonly changed = output<void>();
  readonly notice = output<string>();

  private readonly api = inject(Api);
  protected readonly t = inject(I18n).t;
  protected readonly statusLabel = STATUS_LABEL;
  protected readonly statusBadge = STATUS_BADGE;

  protected readonly related = signal<Related | null>(null);
  protected readonly merged = signal<MergedFingerprint[]>([]);
  protected readonly loading = signal(true);
  protected readonly failed = signal(false);
  protected readonly confirm = signal<Pending | null>(null);
  protected readonly busy = signal(false);
  private readonly failure = signal<unknown>(null);
  protected readonly confirmError = computed(() =>
    this.failure() === null ? '' : apiError(this.failure()),
  );

  protected readonly rows = computed<Row[]>(() => {
    const now = Date.now();
    return (this.related()?.data ?? []).map((issue) => {
      const { type, message } = splitTitle(issue.title, issue.type);
      return {
        issue,
        type,
        message,
        together: plural('related.together', issue.together),
        last: this.t('related.last', { ago: ago(issue.last_together, now) }),
        lastTitle: fullDate(issue.last_together),
      };
    });
  });

  protected readonly mergedRows = computed<MergedRow[]>(() => {
    const now = Date.now();
    return this.merged().map((fp) => {
      const { type, message } = splitTitle(fp.title, '');
      return {
        fp,
        type,
        message,
        events: plural('related.events', fp.count),
        last: ago(fp.last_seen, now),
        lastTitle: fullDate(fp.last_seen),
      };
    });
  });

  protected readonly dialog = computed(() => {
    const c = this.confirm();
    if (!c) {
      return null;
    }
    const p = { id: c.id };
    return c.kind === 'merge'
      ? {
          heading: this.t('merge.title', p),
          text:
            c.state ===
            mergeState({
              status: this.status(),
              resolved_in_release: this.resolvedIn() ?? null,
              fixed_in_release: this.fixedIn(),
            })
              ? this.t('merge.text', p)
              : `${this.t('merge.text', p)} ${this.t('merge.statuses')}`,
          confirm: this.t('merge.confirm'),
          busy: this.t('merge.busy'),
        }
      : {
          heading: this.t('split.title', p),
          text: this.t('split.text'),
          confirm: this.t('split.confirm'),
          busy: this.t('split.busy'),
        };
  });

  private sub?: Subscription;

  constructor() {
    effect(() => {
      const id = this.issueId();
      this.version();
      untracked(() => this.load(id));
    });
    inject(DestroyRef).onDestroy(() => this.sub?.unsubscribe());
  }

  private load(id: number): void {
    this.sub?.unsubscribe();
    this.failed.set(false);
    this.sub = forkJoin([this.api.related(id), this.api.mergedFingerprints(id)]).subscribe({
      next: ([related, merged]) => {
        this.related.set(related);
        this.merged.set(merged.data);
        this.loading.set(false);
      },
      error: () => {
        this.failed.set(true);
        this.loading.set(false);
      },
    });
  }

  protected retry(): void {
    this.loading.set(true);
    this.load(this.issueId());
  }

  protected askMerge(i: Issue): void {
    this.ask({ kind: 'merge', id: i.id, state: mergeState(i) });
  }

  protected ask(p: Pending): void {
    this.failure.set(null);
    this.confirm.set(p);
  }

  protected cancel(): void {
    if (!this.busy()) {
      this.confirm.set(null);
    }
  }

  protected run(): void {
    const c = this.confirm();
    if (!c || this.busy()) {
      return;
    }
    this.busy.set(true);
    this.failure.set(null);
    const call =
      c.kind === 'merge'
        ? this.api.merge(this.issueId(), [c.id])
        : this.api.unmerge(this.issueId(), c.fingerprint);
    call.subscribe({
      next: (issue) => {
        this.busy.set(false);
        this.confirm.set(null);
        this.notice.emit(
          c.kind === 'merge'
            ? this.t('merge.done', { id: issue.id })
            : this.t('split.done', { id: issue.id }),
        );
        this.changed.emit();
      },
      error: (err) => {
        this.busy.set(false);
        this.failure.set(err);
      },
    });
  }
}
