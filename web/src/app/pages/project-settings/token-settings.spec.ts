import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { signInAs } from '../../core/access.testing';
import type { ApiToken } from '../../core/api';
import { I18n, lang } from '../../core/i18n';
import { spanishLeft } from '../../core/i18n.testing';
import { defaultExpiry, expiryInstant, TokenSettings } from './token-settings';

const PROJECTS = {
  data: [
    { id: 4, name: 'front', dsn: '' },
    { id: 7, name: 'backend', dsn: '' },
  ],
};

const token = (over: Partial<ApiToken> = {}): ApiToken => ({
  id: 5,
  name: 'backend-agent',
  scope: 'write',
  projects: [7],
  created_at: new Date(Date.now() - 3_600_000).toISOString(),
  last_used_at: null,
  revoked_at: null,
  expires_at: '2027-03-01T00:00:00Z',
  expired: false,
  created_by: 'ana',
  ...over,
});

describe('TokenSettings', () => {
  let http: HttpTestingController;

  beforeEach(() => {
    lang.set('es');
    TestBed.configureTestingModule({
      providers: [provideRouter([]), provideHttpClient(), provideHttpClientTesting()],
    });
    http = TestBed.inject(HttpTestingController);
  });

  afterEach(() => {
    http.verify();
    lang.set('es');
  });

  async function render(tokens: ApiToken[] = []) {
    const fixture = TestBed.createComponent(TokenSettings);
    fixture.detectChanges();
    http.expectOne('/api/0/tokens/').flush({ data: tokens });
    http.expectOne('/api/0/projects/').flush(PROJECTS);
    await fixture.whenStable();
    fixture.detectChanges();
    return { fixture, el: fixture.nativeElement as HTMLElement };
  }

  function radios(el: HTMLElement, name: string) {
    return Array.from(el.querySelectorAll<HTMLInputElement>(`input[name=${name}]`));
  }

  it('lista los tokens con su alcance, sus proyectos, quién lo creó y si caduca', async () => {
    signInAs('admin');
    const { el } = await render([
      token(),
      token({
        id: 6,
        name: 'ci',
        scope: 'admin',
        projects: null,
        expires_at: null,
        created_by: null,
      }),
      token({ id: 8, name: 'viejo', scope: 'read', expired: true }),
      token({ id: 9, name: 'fuera', revoked_at: new Date().toISOString() }),
    ]);
    const rows = Array.from(el.querySelectorAll('.token'));
    expect(rows.map((r) => r.querySelector('.token__name')?.textContent)).toEqual([
      'backend-agent',
      'ci',
      'viejo',
      'fuera',
    ]);
    expect(rows[0].querySelector('.sp-badge')?.textContent?.trim()).toBe('Escribir');
    expect(rows[0].querySelector('.sp-badge')?.className).toContain('sp-badge--yellow');
    expect(rows[0].querySelector('.token__meta')?.textContent).toContain('backend');
    // Caduca a las 00:00 UTC del 1 de marzo: es ese día en cualquier zona horaria.
    expect(rows[0].querySelector('.token__meta')?.textContent).toContain(
      'Caduca el 1 mar 2027 (UTC)',
    );
    expect(rows[0].querySelector('.token__meta--sub')?.textContent).toContain('de ana');
    expect(rows[1].querySelector('.sp-badge')?.textContent?.trim()).toBe('Administrar');
    expect(rows[1].querySelector('.token__meta')?.textContent).toContain('Todos los proyectos');
    expect(rows[1].querySelector('.token__meta')?.textContent).toContain('No caduca');
    expect(rows[1].querySelector('.token__meta--sub')?.textContent).toContain(
      'desde la línea de órdenes',
    );
    expect(rows[2].classList).toContain('token--off');
    expect(rows[2].querySelector('.token__meta')?.textContent).toContain('Caducó el');
    expect(rows[3].querySelector('.token__meta')?.textContent).toContain('Revocado el');
    // Solo los que no están revocados se pueden revocar.
    expect(rows.map((r) => r.querySelector('.token__revoke') !== null)).toEqual([
      true,
      true,
      true,
      false,
    ]);
  });

  it('propone leer, todos los proyectos y caducar en 90 días, y se puede quitar la fecha', async () => {
    signInAs('admin');
    const { fixture, el } = await render();
    el.querySelector<HTMLButtonElement>('.section__head .btn--primary')?.click();
    fixture.detectChanges();
    expect(radios(el, 'scope').map((r) => [r.value, r.checked])).toEqual([
      ['read', true],
      ['write', false],
      ['admin', false],
    ]);
    expect(radios(el, 'projects').map((r) => [r.value, r.checked])).toEqual([
      ['all', true],
      ['some', false],
    ]);
    const expires = el.querySelector<HTMLInputElement>('input[name=expires]')!;
    expect(expires.checked).toBe(true);
    const date = el.querySelector<HTMLInputElement>('input[name=expires_on]')!;
    expect(date.value).toBe(defaultExpiry());
    const in90 = new Date();
    in90.setDate(in90.getDate() + 90);
    expect(new Date(expiryInstant(date.value)).getUTCDate()).toBe(in90.getDate());

    const name = el.querySelector<HTMLInputElement>('input[name=name]')!;
    name.value = 'backend-agent';
    name.dispatchEvent(new Event('input'));
    radios(el, 'scope')[1].click();
    expires.click();
    fixture.detectChanges();
    expect(el.querySelector('input[name=expires_on]')).toBeNull();
    expect(el.querySelector('.editor')?.textContent).toContain('No caduca');

    el.querySelector<HTMLButtonElement>('.editor button[type=submit]')?.click();
    const req = http.expectOne('/api/0/tokens/');
    expect(req.request.method).toBe('POST');
    expect(req.request.body).toEqual({
      name: 'backend-agent',
      scope: 'write',
      projects: null,
      expires_at: null,
    });
    req.flush(
      { token: token({ id: 11, projects: null, expires_at: null }), secret: 'mlt_secreto' },
      { status: 201, statusText: 'Created' },
    );
    fixture.detectChanges();
    expect(el.querySelector('.editor')).toBeNull();
    expect(el.querySelector('.secret__value')?.textContent).toBe('mlt_secreto');
    expect(el.querySelectorAll('.token')).toHaveLength(1);
    el.querySelector<HTMLButtonElement>('.secret__row .btn:last-child')?.click();
    fixture.detectChanges();
    expect(el.querySelector('.secret__value')).toBeNull();
  });

  it('con caducidad manda el principio de ese día, y solo los proyectos elegidos', async () => {
    signInAs('admin');
    const { fixture, el } = await render();
    el.querySelector<HTMLButtonElement>('.section__head .btn--primary')?.click();
    fixture.detectChanges();
    const name = el.querySelector<HTMLInputElement>('input[name=name]')!;
    name.value = ' ci ';
    name.dispatchEvent(new Event('input'));
    radios(el, 'projects')[1].click();
    fixture.detectChanges();
    const submit = el.querySelector<HTMLButtonElement>('.editor button[type=submit]')!;
    expect(submit.disabled).toBe(true);
    expect(el.querySelector('.project-list')?.textContent).toContain('Elige al menos un proyecto.');
    el.querySelector<HTMLInputElement>('input[name=project-7]')?.click();
    const date = el.querySelector<HTMLInputElement>('input[name=expires_on]')!;
    date.value = '2027-06-30';
    date.dispatchEvent(new Event('change'));
    fixture.detectChanges();
    expect(submit.disabled).toBe(false);
    submit.click();
    const req = http.expectOne('/api/0/tokens/');
    expect(req.request.body).toEqual({
      name: 'ci',
      scope: 'read',
      projects: [7],
      expires_at: '2027-06-30T00:00:00.000Z',
    });
    req.flush(
      { error: 'a token named "ci" already exists' },
      { status: 409, statusText: 'Conflict' },
    );
    fixture.detectChanges();
    expect(el.querySelector('.editor [role=alert]')?.textContent).toContain(
      'No se ha podido crear el token',
    );
  });

  it('la fecha de caducidad es la de la línea de órdenes: ese día a las 00:00 UTC', () => {
    expect(expiryInstant('2027-06-30')).toBe('2027-06-30T00:00:00.000Z');
    expect(expiryInstant('2027-01-01')).toBe('2027-01-01T00:00:00.000Z');
  });

  it('un miembro no puede dar el alcance de administrador y ve que solo están los suyos', async () => {
    signInAs('member');
    const { fixture, el } = await render();
    expect(el.querySelector('.section__lede')?.textContent).toContain('Ves los que has creado tú.');
    el.querySelector<HTMLButtonElement>('.section__head .btn--primary')?.click();
    fixture.detectChanges();
    expect(radios(el, 'scope').map((r) => r.value)).toEqual(['read', 'write']);
  });

  it('revoca un token tras confirmarlo', async () => {
    signInAs('admin');
    const { fixture, el } = await render([token()]);
    el.querySelector<HTMLButtonElement>('.token__revoke')?.click();
    fixture.detectChanges();
    const dialog = el.querySelector('[role=alertdialog]');
    expect(dialog?.textContent).toContain('¿Revocar backend-agent?');
    dialog?.querySelectorAll<HTMLButtonElement>('button')[1].click();
    const req = http.expectOne('/api/0/tokens/5/');
    expect(req.request.method).toBe('DELETE');
    req.flush(null, { status: 204, statusText: 'No Content' });
    fixture.detectChanges();
    expect(el.querySelector('[role=alertdialog]')).toBeNull();
    expect(el.querySelector('.token')?.classList).toContain('token--off');
    expect(el.querySelector('.token__revoke')).toBeNull();
  });

  it('en inglés no queda texto en español', async () => {
    signInAs('admin');
    TestBed.inject(I18n).set('en');
    const { fixture, el } = await render([token(), token({ id: 6, expired: true })]);
    el.querySelector<HTMLButtonElement>('.section__head .btn--primary')?.click();
    fixture.detectChanges();
    radios(el, 'projects')[1].click();
    fixture.detectChanges();
    expect(el.textContent).toContain('API tokens');
    expect(spanishLeft(el)).toEqual([]);
  });
});
