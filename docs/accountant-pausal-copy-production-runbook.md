# Инструкция по копированию паушал-данных в production

Инструкция по применению команды `accountant-pausal-copy` в production.

## Что важно знать о production

Production использует:

- `scripts/compose.sh` для всех операций Compose; не вызывайте `docker compose` напрямую.
- Бинарник `/app/buh` внутри контейнера `app`.
- Каталог `${BUH_DATA_DIR:-/srv/buh_prod/data}`, смонтированный внутри контейнера как `/data`.
- Immutable Docker image, заданный через digest.

Команда копирует только данные, принадлежащие бухгалтеру. Она не запускает миграции или DDL, не удаляет данные и не изменяет исходный граф. Данные предпринимателя и merge-маркеры не копируются; pairing у целевых профилей очищается.

## 1. Проверить, что команда развернута

На production-сервере:

```bash
cd /srv/buh_prod

./scripts/compose.sh ps
./scripts/compose.sh exec -T app ./buh accountant-pausal-copy --help
```

Если команда неизвестна, сначала разверните image с новой версией приложения:

```bash
./scripts/deploy.sh deploy
```

Либо запустите workflow **Production deployment** в репозитории `buh`. Не подменяйте immutable image вручную на тег `:main`.

## 2. Подготовить файл с PIB

Создайте файл, где каждый PIB находится на отдельной строке. Пустые строки и строки, начинающиеся с `#`, разрешены. Команда принимает не более 200 уникальных корректных PIB.

При стандартном каталоге данных production скопируйте файл на сервер:

```bash
scp -P 22022 accountant-pibs.txt \
  deploy@SERVER:/srv/buh_prod/data/accountant-copy-pibs.txt
```

На сервере:

```bash
chmod 600 /srv/buh_prod/data/accountant-copy-pibs.txt
sha256sum /srv/buh_prod/data/accountant-copy-pibs.txt
```

Если в `.env` задан собственный `BUH_DATA_DIR`, поместите файл в этот каталог. Внутри контейнера приложения он будет доступен по адресу:

```text
/data/accountant-copy-pibs.txt
```

## 3. Обязательно выполнить dry-run

Используйте точные email двух существующих разных бухгалтеров:

```bash
cd /srv/buh_prod
set -o pipefail

SOURCE='source-accountant@example.com'
TARGET='target-accountant@example.com'

./scripts/compose.sh exec -T app ./buh accountant-pausal-copy \
  --from "$SOURCE" \
  --to "$TARGET" \
  --pibs-file /data/accountant-copy-pibs.txt \
  --dry-run \
  2>&1 | tee /tmp/accountant-copy-dry-run.log
```

Проверьте, что вывод содержит:

```text
status: planned
pairing: cleared=true
```

Также проверьте количество PIB и итоговые количества профилей, slip, книг, записей, history и пропущенных merge-маркеров. Dry-run работает только на чтение.

## 4. Выполнить копирование

После dry-run не изменяйте файл PIB и значения email. Выполните:

```bash
set -o pipefail

./scripts/compose.sh exec -T app ./buh accountant-pausal-copy \
  --from "$SOURCE" \
  --to "$TARGET" \
  --pibs-file /data/accountant-copy-pibs.txt \
  2>&1 | tee /tmp/accountant-copy-apply.log
```

Успешный результат должен содержать:

```text
status: committed
committed: true
rolled-back: false
```

При ошибке команда должна завершиться с ненулевым кодом и вывести:

```text
status: rolled-back
committed: false
rolled-back: true
```

После ошибки не запускайте команду повторно вслепую: сначала проверьте отчёт и состояние базы. После успешного запуска повторная попытка тех же PIB ожидаемо завершится конфликтом, потому что целевой бухгалтер уже будет содержать эти профили.
