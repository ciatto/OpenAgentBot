Plano: validar o estado incremental da contagem de server/thread-events.ts contra o laço original, medir blocos em memória de 64 KiB e manter a execução isolada. Reversão por remoção deste diretório. Nenhuma mudança no serviço.

Linux, Node 24 e Rust estável com alvo musl. Execute neste diretório em um checkout confiável. O comparador executa o laço extraído de thread-events.ts, sem abrir históricos reais.

```sh
set -eu
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
rustc --target x86_64-unknown-linux-musl -C linker=rust-lld --test lines.rs -o "$tmp/tests"
"$tmp/tests"
rustc --target x86_64-unknown-linux-musl -C linker=rust-lld -O lines.rs -o "$tmp/lines"
node compare.mjs "$tmp/lines"
```

Cada processo lê o mesmo bloco sintético uma vez e acumula estado por 2100 passagens. A latência e a vazão excluem as 100 primeiras. CPU da thread principal por passagem inclui aquecimento e instrumentação. O pico residente é do processo inteiro. O custo de IPC, disco, cache e inicialização fica fora das latências. O resultado não estima a economia do serviço. Não instalar o executável em produção.
