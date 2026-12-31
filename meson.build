project('snipo', meson_version: '>=1.3.0', default_options: ['buildtype=release'])

go = find_program('go')
source = meson.project_source_root()
binary = 'snipo'
if host_machine.system() == 'windows'
  binary += '.exe'
endif

python = import('python').find_installation()
profile = get_option('debug') ? 'debug' : 'compact'
build_command = [python, files('scripts/meson-go.py'), go.full_path(), source,
                 '@OUTPUT@', profile]

# Go tracks transitive imports, generated files and embed inputs in its own cache.
custom_target('snipo',
  output: binary,
  command: build_command,
  build_always_stale: true,
  install: true,
  install_dir: get_option('bindir'),
)

race = get_option('race') ? ['-race'] : []
test('go', go, args: ['test', '-mod=readonly', race, './...'],
  workdir: source, timeout: 300)

snippy = host_machine.system() == 'windows' ? 'snippy.exe' : 'snippy'
custom_target('snippy',
  output: snippy,
  command: [go, '-C', source / 'tui', 'build', '-mod=readonly',
            (get_option('debug') ? [] : ['-trimpath', '-ldflags=-s -w']),
            '-o', meson.project_build_root() / snippy, './cmd/snippy'],
  build_always_stale: true,
  build_by_default: false,
)
test('tui', go, args: ['test', '-mod=readonly', './...'],
  workdir: source / 'tui', timeout: 300)

npm = find_program('npm', required: false)
bash = find_program('bash', required: false)
if npm.found() and bash.found()
  run_target('setup-extensions',
    command: [bash, '-c', '"$1" --prefix "$2" ci && "$1" --prefix "$2" run build --workspace @snipo/api-client',
              'setup-extensions', npm, source])
  run_target('browser-extensions', command: [bash, files('extension/build.sh'), 'all'])
  run_target('vscode-extension', command: [npm, '--prefix', source / 'vscode-extension',
                                           'run', 'vscode:prepublish'])
endif
