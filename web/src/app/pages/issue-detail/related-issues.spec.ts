import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import type { MergedFingerprint, RelatedIssue } from '../../core/api';
import { lang } from '../../core/i18n';
import { spanishLeft } from '../../core/i18n.testing';
import { RelatedIssues } from './related-issues';

const minutesAgo = (n: number) => new Date(Date.now() - n * 60_000).toISOString();

const related = (over: Partial<RelatedIssue> = {}): RelatedIssue => ({
  id: 7,
  project_id: 4,
  project: 'front',
  title: 'HTTPError: 502 Bad Gateway',
  culprit: 'https://api.example.com/orders',
  type: 'HTTPError',
  level: 'error',
  status: 'open',
  count: 9,
  user_count: 2,
  first_seen: minutesAgo(600),
  last_seen: minutesAgo(5),
  last_release: null,
  resolved_in_release: null,
  last_regression: null,
  together: 3,
  last_together: minutesAgo(5),
  ...over,
});

const merged = (): MergedFingerprint => ({
  fingerprint: 'a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6',
  grouping_version: 2,
  origin_issue_id: 9,
  title: 'TypeError: order is undefined',
  culprit: 'checkout.ts',
  count: 4,
  first_seen: minutesAgo(900),
  last_seen: minutesAgo(30),
  merged_at: minutesAgo(20),
  status: 'open',
});

describe('RelatedIssues', () => {
  let http: HttpTestingController;

  beforeEach(() => {
    lang.set('es');
    TestBed.configureTestingModule({
      providers: [provideRouter([]), provideHttpClient(), provideHttpClientTesting()],
    });
    http = TestBed.inject(HttpTestingController);
  });

  afterEach(() => http.verify());

  async function render(
    data: RelatedIssue[] = [related()],
    fps: MergedFingerprint[] = [merged()],
    pending = false,
  ) {
    const fixture = TestBed.createComponent(RelatedIssues);
    fixture.componentRef.setInput('issueId', 5);
    const events = { changed: 0, notice: [] as string[] };
    fixture.componentInstance.changed.subscribe(() => events.changed++);
    fixture.componentInstance.notice.subscribe((n) => events.notice.push(n));
    fixture.detectChanges();
    http.expectOne('/api/0/issues/5/related/').flush({ issue_id: 5, data, pending });
    http.expectOne('/api/0/issues/5/fingerprints/').flush({ data: fps });
    await fixture.whenStable();
    fixture.detectChanges();
    return { fixture, el: fixture.nativeElement as HTMLElement, events };
  }

  function button(el: HTMLElement, text: string): HTMLButtonElement {
    const b = Array.from(el.querySelectorAll('button')).find((x) => x.textContent?.includes(text));
    if (!b) {
      throw new Error(`no hay botón «${text}»`);
    }
    return b;
  }

  it('pinta los relacionados con cuántas veces coincidieron y cuándo, y las huellas fusionadas', async () => {
    const { el } = await render();
    const rows = el.querySelectorAll('.rel__item');
    expect(rows.length).toBe(2);
    const first = rows[0] as HTMLElement;
    expect(first.querySelector('a.rel__title')?.getAttribute('href')).toBe('/issues/7');
    expect(first.textContent).toContain('#7');
    expect(first.textContent).toContain('HTTPError');
    expect(first.textContent).toContain('Juntos en 3 spans');
    expect(first.querySelector('time')?.textContent).toContain('el último');
    const second = rows[1] as HTMLElement;
    expect(el.querySelector('.sub')?.textContent).toContain('Fusionados en este error');
    expect(second.textContent).toContain('Era el #9');
    expect(second.textContent).toContain('4 eventos');
    expect(second.querySelector('.rel__fp')?.textContent).toBe('a1b2c3d4');
    expect(el.querySelector('.note')).toBeNull();
  });

  it('sin relacionados lo dice, y avisa si aún se rellenan los eventos antiguos', async () => {
    const { el } = await render([], [], true);
    expect(el.textContent).toContain('Ningún otro error ha salido en la misma traza');
    expect(el.querySelector('.note')?.textContent).toContain('Aún se están indexando');
    expect(el.querySelector('.sub')).toBeNull();
  });

  it('fusiona un relacionado aquí tras confirmar y avisa al detalle', async () => {
    const { fixture, el, events } = await render();
    button(el, 'Fusionar aquí').click();
    fixture.detectChanges();
    const dialog = el.querySelector('app-confirm-dialog') as HTMLElement;
    expect(dialog.textContent).toContain('¿Fusionar el #7 en este error?');
    (dialog.querySelector('.btn--danger') as HTMLButtonElement).click();
    const req = http.expectOne('/api/0/issues/5/merge/');
    expect(req.request.method).toBe('POST');
    expect(req.request.body).toEqual({ issues: [7] });
    req.flush({ ...related({ id: 5 }) });
    fixture.detectChanges();
    expect(el.querySelector('app-confirm-dialog')).toBeNull();
    expect(events.changed).toBe(1);
    expect(events.notice).toEqual(['Fusionado en el #5']);
  });

  it('si los estados no coinciden, el diálogo de fusionar dice que quedará abierto', async () => {
    const { fixture, el } = await render([related({ status: 'silenced' })]);
    fixture.componentRef.setInput('status', 'resolved');
    fixture.detectChanges();
    button(el, 'Fusionar aquí').click();
    fixture.detectChanges();
    const dialog = el.querySelector('app-confirm-dialog') as HTMLElement;
    expect(dialog.textContent).toContain('recupera su estado, su asignación y su historial');
    // Lo que no vuelve al separar también se dice.
    expect(dialog.textContent).toContain('sus comentarios y enlaces se quedan aquí');
    expect(dialog.textContent).toContain('los contadores de las reglas de aviso empiezan de cero');
    expect(dialog.textContent).toContain(
      'Sus estados, o las releases en que se resolvieron, no coinciden: el error que quede pasará a abierto.',
    );
  });

  it('con el mismo estado pero resuelto en otra release, también avisa', async () => {
    const { fixture, el } = await render([
      related({ status: 'resolved_next', resolved_in_release: 'web@1.2.0' }),
    ]);
    fixture.componentRef.setInput('status', 'resolved_next');
    fixture.componentRef.setInput('resolvedIn', 'web@1.0.0');
    fixture.detectChanges();
    button(el, 'Fusionar aquí').click();
    fixture.detectChanges();
    expect(el.querySelector('app-confirm-dialog')?.textContent).toContain(
      'no coinciden: el error que quede pasará a abierto.',
    );
  });

  it('con el mismo estado no avisa de nada', async () => {
    const { fixture, el } = await render([related({ status: 'resolved' })]);
    fixture.componentRef.setInput('status', 'resolved');
    fixture.detectChanges();
    button(el, 'Fusionar aquí').click();
    fixture.detectChanges();
    expect(el.querySelector('app-confirm-dialog')?.textContent).not.toContain('no coinciden');
  });

  it('cada huella fusionada enseña el estado con el que volverá al separarla', async () => {
    const { el } = await render([], [{ ...merged(), status: 'resolved' }]);
    expect(el.querySelector('.rel__item .sp-badge')?.textContent?.trim()).toBe('Resuelto');
  });

  it('separa una huella fusionada', async () => {
    const { fixture, el, events } = await render();
    button(el, 'Separar').click();
    fixture.detectChanges();
    (el.querySelector('app-confirm-dialog .btn--danger') as HTMLButtonElement).click();
    const req = http.expectOne('/api/0/issues/5/unmerge/');
    expect(req.request.body).toEqual({ fingerprint: 'a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6' });
    req.flush({ ...related({ id: 9 }) });
    fixture.detectChanges();
    expect(events.changed).toBe(1);
    expect(events.notice).toEqual(['Separado en el #9']);
  });

  it('si la API rechaza la fusión, el diálogo sigue abierto con el error', async () => {
    const { fixture, el, events } = await render();
    button(el, 'Fusionar aquí').click();
    fixture.detectChanges();
    (el.querySelector('app-confirm-dialog .btn--danger') as HTMLButtonElement).click();
    http
      .expectOne('/api/0/issues/5/merge/')
      .flush(
        { error: 'invalid parameter: only issues of the same project can be merged' },
        { status: 400, statusText: 'Bad Request' },
      );
    fixture.detectChanges();
    expect(el.querySelector('app-confirm-dialog [role="alert"]')?.textContent).toContain(
      'parámetro no válido: solo se pueden fusionar issues del mismo proyecto',
    );
    expect(events.changed).toBe(0);
  });

  it('si falla la carga, deja reintentar', async () => {
    const fixture = TestBed.createComponent(RelatedIssues);
    fixture.componentRef.setInput('issueId', 5);
    fixture.detectChanges();
    http
      .expectOne('/api/0/issues/5/related/')
      .flush(null, { status: 500, statusText: 'Server Error' });
    // Si una falla, forkJoin cancela la otra.
    expect(http.expectOne('/api/0/issues/5/fingerprints/').cancelled).toBe(true);
    await fixture.whenStable();
    fixture.detectChanges();
    const el = fixture.nativeElement as HTMLElement;
    expect(el.querySelector('[role="alert"]')?.textContent).toContain(
      'No se han podido cargar los errores relacionados',
    );
    button(el, 'Reintentar').click();
    http.expectOne('/api/0/issues/5/related/').flush({ issue_id: 5, data: [], pending: false });
    http.expectOne('/api/0/issues/5/fingerprints/').flush({ data: [] });
  });

  it('en inglés no queda nada en español', async () => {
    lang.set('en');
    const { fixture, el } = await render([related()], [merged()], true);
    expect(el.textContent).toContain('Together in 3 spans');
    button(el, 'Merge here').click();
    fixture.detectChanges();
    expect(spanishLeft(el)).toEqual([]);
  });
});
