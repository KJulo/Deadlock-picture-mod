// Every user-facing string on the site, per language. `es` is the source of truth: `en` must
// have exactly the same keys (TypeScript enforces it). Strings used with set:html may contain
// inline markup; everything else is plain text.

export const languages = { es: 'Español', en: 'English' } as const;
export type Lang = keyof typeof languages;
export const defaultLang: Lang = 'es';

const es = {
  meta: {
    title: '{name} — tu foto en el contenedor de almas',
    tagline: 'Encierra a quien quieras en el contenedor de almas.',
    description:
      'Convierte tu foto en el contenedor de almas de Deadlock: vista previa 3D fiel al juego y un .vpk listo para Deadlock Mod Manager.',
  },
  header: {
    home: '{name}, inicio',
    sections: 'Secciones',
    workshop: 'Taller',
    install: 'Instalar',
    faq: 'Preguntas',
    language: 'Idioma',
  },
  workshop: {
    title: 'Taller',
    canvas: 'Vista previa 3D del contenedor de almas. Arrastra para girarla.',
    viewerOptions: 'Opciones de la vista previa',
    spin: 'Girar',
    effects: 'Brillo',
    pulse: 'Pulso',
    outline: 'Contorno',
    lod: 'Detalle',
    lods: ['Cerca', 'Media', 'Lejos', 'Mínimo (en el juego)'],
    photo: 'La foto',
    dropHtml: '<strong>Elige una foto</strong> o arrástrala aquí',
    formats: 'JPEG · PNG · WebP · hasta',
    templatesLabel: 'o elige una',
    templates: {
      cat: 'Gato', eye: 'Ojo', skull: 'Calavera', heart: 'Corazón', moon: 'Luna', flame: 'Llama',
      eightBall: 'Bola ocho', duck: 'Pato', crystal: 'Cristal',
    },
    templateError: 'No se pudo preparar la plantilla.',
    thumbAlt: 'Vista del sello: arrastra la foto para moverla.',
    hint: 'Arrastra la foto. Rueda o pellizco para zoom.',
    zoom: 'Zoom',
    turn: 'Giro',
    turnLeft: 'Girar 90° a la izquierda',
    turnRight: 'Girar 90° a la derecha',
    reset: 'Centrar',
    framing: 'Encuadre',
    history: 'Historial',
    undo: 'Deshacer',
    redo: 'Rehacer',
    resetAll: 'Reiniciar',
    resetAllTitle: 'Volver al diseño inicial (conserva tu foto)',
    legendLeft: 'Clic izq.', legendMove: 'mover sello',
    legendRight: 'Clic der.', legendRotate: 'girar',
    legendWheel: 'Rueda', legendZoom: 'zoom',
    legendTouch: 'Arrastra un sello para moverlo; fuera de él, gira.',
    sealList: 'Sellos', addSeal: 'Añadir sello', applyAll: 'Aplicar a todos', deleteSeal: 'Eliminar sello', sealName: 'Sello', moveLimit: 'En medallones y envoltura no se pueden mover los sellos.',
    retry: 'Reintentar',
    shape: 'La forma',
    shapesLegend: 'Modelo 3D',
    shapes: { sphere: 'Esfera', cube: 'Dado', gem: 'Gema', coin: 'Moneda', egg: 'Huevo', d20: 'Dado de 20', capsule: 'Cápsula', heart: 'Corazón', brilliant: 'Brillante', medallions: 'Medallones' },
    layoutLegend: 'Sellos',
    layouts: {
      cube6: { name: 'Seis sellos', note: 'La foto seis veces: se ve entera caiga como caiga.' },
      twice: { name: 'Dos caras', note: 'Dos fotos grandes, una por lado.' },
      wrap: { name: 'Envoltura', note: 'Una sola foto envolviendo toda la esfera.' },
      single: { name: 'Una cara', note: 'Una sola foto; con el tamaño eliges cuánto de la esfera cubre.' },
    },
    stickerSize: 'Tamaño del sello',
    ringWidth: 'Grosor del aro',
    relief: 'Relieve',
    colors: 'Los colores',
    background: 'Fondo',
    ring: 'Aro',
    otherColor: 'Otro color',
    otherBackground: 'Otro color de fondo',
    otherRing: 'Otro color de aro',
    swatches: {
      soul: 'Alma', abyss: 'Abismo', brass: 'Latón', blood: 'Sangre', bone: 'Hueso', onyx: 'Ónix',
    },
    advanced: 'Ajustes avanzados',
    wrapBack: 'Parte trasera',
    backModes: {
      mirror: { name: 'Espejo', note: 'Repite la foto en espejo por detrás.' },
      flip: { name: 'Invertida', note: 'Repite la foto invertida por detrás.' },
      color: { name: 'Color', note: 'Rellena la parte trasera con el color de fondo.' },
    },
    contrast: 'Contraste',
    saturation: 'Saturación',
    roughness: 'Rugosidad de la foto',
    bgRoughness: 'Rugosidad del fondo',
    metal: 'Metal',
    finish: 'Acabado',
    finishes: {
      glossy: { name: 'Brillante', note: 'Superficie pulida con reflejos nítidos.' },
      satin: { name: 'Satinado', note: 'Brillo suave, a medio camino entre brillante y mate.' },
      matte: { name: 'Mate', note: 'Sin brillo: la luz se reparte de forma uniforme.' },
      metallic: { name: 'Metálico', note: 'Reflejos tintados del color, como metal pulido.' },
      custom: { name: 'Personalizado', note: 'Valores propios en los ajustes avanzados.' },
    },
    forgeTitle: 'Forjar',
    modName: 'Nombre del mod (opcional)',
    forgeButton: 'Forjar el .vpk',
    coverButton: 'Descargar portada',
    coverHint: 'Al agregar el .vpk en Mod Manager, elígela como imagen del mod.',
  },
  // Strings the workshop script shows at runtime. {placeholders} are filled in by the script.
  status: {
    needPhoto: 'Primero, una foto.',
    connecting: 'Conectando con el taller…',
    offline: 'El taller está cerrado por ahora (no responde el servidor). Vuelve en un rato.',
    noServer: 'Sin conexión con el servidor.',
    rendering: 'Grabando los sellos…',
    tooManyPhotos: 'Puedes usar hasta seis fotos.',
    tooBig: 'La foto pesa {size} MB; el máximo es {max} MB.',
    tooBigTotal: 'Las fotos suman {size} MB; el máximo total es {max} MB.',
    forging: 'Forjando…',
    done: 'Hecho. Instálalo con Deadlock Mod Manager.',
  },
  // Backend error codes (backend/internal/api) → message. Unknown codes fall back to the server's text.
  errors: {
    bad_photo: 'No se pudo leer la foto; usa JPEG, PNG, GIF o WebP.',
    photo_too_large: 'La foto es demasiado grande.',
    busy: 'El servidor está ocupado; inténtalo de nuevo en unos segundos.',
    rate_limited: 'Demasiadas solicitudes; inténtalo de nuevo en unos segundos.',
    bad_params: 'Parámetros no válidos.',
    bad_shape: 'Modelo 3D desconocido.',
    bad_request: 'No se pudo leer el envío.',
    missing_photo: 'Falta la foto.',
    bad_lod: 'Nivel de detalle no válido.',
    bad_size: 'Tamaño de vista previa no válido.',
    no_preview: 'La vista previa no está disponible para este modelo.',
    internal: 'Error interno del servidor.',
  },
  install: {
    title: 'Instalar',
    console: 'Consola',
    copy: 'Copiar',
    copied: 'Copiado',
    steps: [
      'En <strong>Deadlock Mod Manager</strong>, agrega el <code>.vpk</code> como mod local y elige la portada como imagen.',
      'Actívalo y apaga otros mods del contenedor.',
      'Para verlo al tiro, en la consola de una partida privada:',
    ],
  },
  faq: {
    title: 'Preguntas',
    items: [
      ['¿Lo ven los demás?', 'No. Solo cambia tu instalación.'],
      ['¿Guardan mi foto?', 'No. Se procesa en memoria y se descarta.'],
      ['¿Me pueden banear?', 'Es un mod visual local, como los de Deadlock Mod Manager. Igual, no es oficial.'],
    ] as [string, string][],
  },
  footer: {
    disclaimer: 'Hecho por fans. Sin relación con Valve.',
    code: 'Código en GitHub',
  },
};

export type Dict = typeof es;

const en: Dict = {
  meta: {
    title: '{name} — your photo on the soul container',
    tagline: 'Lock anyone you like inside the soul container.',
    description:
      "Turn your photo into Deadlock's soul container: a game-faithful 3D preview and a .vpk ready for Deadlock Mod Manager.",
  },
  header: {
    home: '{name}, home',
    sections: 'Sections',
    workshop: 'Workshop',
    install: 'Install',
    faq: 'FAQ',
    language: 'Language',
  },
  workshop: {
    title: 'Workshop',
    canvas: '3D preview of the soul container. Drag to rotate it.',
    viewerOptions: 'Preview options',
    spin: 'Spin',
    effects: 'Glow',
    pulse: 'Pulse',
    outline: 'Outline',
    lod: 'Detail',
    lods: ['Near', 'Medium', 'Far', 'Lowest (in game)'],
    photo: 'The photo',
    dropHtml: '<strong>Choose a photo</strong> or drop it here',
    formats: 'JPEG · PNG · WebP · up to',
    templatesLabel: 'or pick one',
    templates: {
      cat: 'Cat', eye: 'Eye', skull: 'Skull', heart: 'Heart', moon: 'Moon', flame: 'Flame',
      eightBall: 'Eight ball', duck: 'Duck', crystal: 'Crystal',
    },
    templateError: 'The template could not be prepared.',
    thumbAlt: 'Seal preview: drag the photo to move it.',
    hint: 'Drag the photo. Scroll or pinch to zoom.',
    zoom: 'Zoom',
    turn: 'Turn',
    turnLeft: 'Turn 90° left',
    turnRight: 'Turn 90° right',
    reset: 'Reset',
    framing: 'Framing',
    history: 'History',
    undo: 'Undo',
    redo: 'Redo',
    resetAll: 'Reset',
    resetAllTitle: 'Back to the starting design (keeps your photo)',
    legendLeft: 'Left click', legendMove: 'move seal',
    legendRight: 'Right click', legendRotate: 'rotate',
    legendWheel: 'Wheel', legendZoom: 'zoom',
    legendTouch: 'Drag a seal to move it; anywhere else rotates.',
    sealList: 'Seals', addSeal: 'Add seal', applyAll: 'Apply to all', deleteSeal: 'Delete seal', sealName: 'Seal', moveLimit: 'Seals cannot be moved in medallions or wrap mode.',
    retry: 'Retry',
    shape: 'The shape',
    shapesLegend: '3D model',
    shapes: { sphere: 'Sphere', cube: 'Die', gem: 'Gem', coin: 'Coin', egg: 'Egg', d20: 'D20', capsule: 'Capsule', heart: 'Heart', brilliant: 'Brilliant', medallions: 'Medallions' },
    layoutLegend: 'Seals',
    layouts: {
      cube6: { name: 'Six seals', note: 'The photo six times: it shows in full however it lands.' },
      twice: { name: 'Two sides', note: 'Two big photos, one per side.' },
      wrap: { name: 'Wrap', note: 'A single photo wrapped around the whole sphere.' },
      single: { name: 'One side', note: 'A single photo; the size sets how much of the sphere it covers.' },
    },
    stickerSize: 'Seal size',
    ringWidth: 'Ring width',
    relief: 'Relief',
    colors: 'The colors',
    background: 'Background',
    ring: 'Ring',
    otherColor: 'Other color',
    otherBackground: 'Other background color',
    otherRing: 'Other ring color',
    swatches: {
      soul: 'Soul', abyss: 'Abyss', brass: 'Brass', blood: 'Blood', bone: 'Bone', onyx: 'Onyx',
    },
    advanced: 'Advanced settings',
    wrapBack: 'Back side',
    backModes: {
      mirror: { name: 'Mirror', note: 'Repeats the photo mirrored on the back.' },
      flip: { name: 'Flipped', note: 'Repeats the photo flipped on the back.' },
      color: { name: 'Color', note: 'Fills the back side with the background color.' },
    },
    contrast: 'Contrast',
    saturation: 'Saturation',
    roughness: 'Photo roughness',
    bgRoughness: 'Background roughness',
    metal: 'Metal',
    finish: 'Finish',
    finishes: {
      glossy: { name: 'Glossy', note: 'Polished surface with sharp highlights.' },
      satin: { name: 'Satin', note: 'Soft sheen, halfway between glossy and matte.' },
      matte: { name: 'Matte', note: 'No shine: light spreads evenly.' },
      metallic: { name: 'Metallic', note: 'Highlights tinted by the color, like polished metal.' },
      custom: { name: 'Custom', note: 'Your own values from the advanced settings.' },
    },
    forgeTitle: 'Forge',
    modName: 'Mod name (optional)',
    forgeButton: 'Forge the .vpk',
    coverButton: 'Download cover',
    coverHint: 'When adding the .vpk in Mod Manager, pick it as the mod image.',
  },
  status: {
    needPhoto: 'First, a photo.',
    connecting: 'Connecting to the workshop…',
    offline: 'The workshop is closed for now (the server is not responding). Come back in a while.',
    noServer: 'No connection to the server.',
    rendering: 'Engraving the seals…',
    tooManyPhotos: 'You can use up to six photos.',
    tooBig: 'The photo is {size} MB; the maximum is {max} MB.',
    tooBigTotal: 'The photos total {size} MB; the maximum total is {max} MB.',
    forging: 'Forging…',
    done: 'Done. Install it with Deadlock Mod Manager.',
  },
  errors: {
    bad_photo: 'The photo could not be read; use JPEG, PNG, GIF or WebP.',
    photo_too_large: 'The photo is too large.',
    busy: 'The server is busy; try again in a few seconds.',
    rate_limited: 'Too many requests; try again in a few seconds.',
    bad_params: 'Invalid parameters.',
    bad_shape: 'Unknown 3D model.',
    bad_request: 'The upload could not be read.',
    missing_photo: 'The photo is missing.',
    bad_lod: 'Invalid level of detail.',
    bad_size: 'Invalid preview size.',
    no_preview: 'The preview is not available for this model.',
    internal: 'Internal server error.',
  },
  install: {
    title: 'Install',
    console: 'Console',
    copy: 'Copy',
    copied: 'Copied',
    steps: [
      'In <strong>Deadlock Mod Manager</strong>, add the <code>.vpk</code> as a local mod and pick the cover as its image.',
      'Enable it and turn off other container mods.',
      'To see it right away, in a private match console:',
    ],
  },
  faq: {
    title: 'FAQ',
    items: [
      ['Can others see it?', 'No. It only changes your install.'],
      ['Do you keep my photo?', 'No. It is processed in memory and discarded.'],
      ['Can I get banned?', 'It is a local visual mod, like the ones in Deadlock Mod Manager. Still, it is not official.'],
    ],
  },
  footer: {
    disclaimer: 'Made by fans. Not affiliated with Valve.',
    code: 'Code on GitHub',
  },
};

export const ui: Record<Lang, Dict> = { es, en };

/** The dictionary for the page being rendered (from Astro.currentLocale). */
export function useDict(locale: string | undefined): Dict {
  return ui[locale && locale in ui ? (locale as Lang) : defaultLang];
}

/** Fills {placeholders}: fmt('{a} y {b}', { a: 1, b: 2 }). */
export function fmt(s: string, vars: Record<string, string | number>): string {
  return s.replace(/\{(\w+)\}/g, (m, k) => (k in vars ? String(vars[k]) : m));
}

/** URL of the home page in a given language ('/' for the default, '/en/' otherwise). */
export function homeUrl(lang: Lang): string {
  return lang === defaultLang ? '/' : `/${lang}/`;
}
