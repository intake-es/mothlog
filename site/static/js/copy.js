// Un botón para copiar en cada bloque de código. Sin JavaScript la página se
// lee igual, solo que sin el botón.
for (const pre of document.querySelectorAll('pre')) {
  const box = document.createElement('div')
  box.className = 'code'
  pre.replaceWith(box)
  const button = document.createElement('button')
  button.type = 'button'
  button.className = 'copy'
  button.textContent = 'Copy'
  button.addEventListener('click', async () => {
    const lines = [...pre.querySelectorAll('.line:not(.del)')].map((l) => l.textContent.replace(/\n$/, ''))
    await navigator.clipboard.writeText(lines.length ? lines.join('\n') : pre.textContent.trimEnd())
    button.textContent = 'Copied'
    setTimeout(() => (button.textContent = 'Copy'), 1600)
  })
  box.append(pre, button)
}
