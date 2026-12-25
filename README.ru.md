# Go Arena: Высокопроизводительный Bump-Pointer и Off-Heap Аллокатор

<p align="center">
  <a href="README.md">English 🇬🇧</a> | <b>Русский 🇷🇺</b>
</p>

[![CI](https://github.com/VoolFI71/go-arena/actions/workflows/ci.yml/badge.svg)](https://github.com/VoolFI71/go-arena/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/VoolFI71/go-arena.svg)](https://pkg.go.dev/github.com/VoolFI71/go-arena)
![Go Version](https://img.shields.io/badge/Go-1.21+-00ADD8?logo=go&logoColor=white)
[![Go Report Card](https://goreportcard.com/badge/github.com/VoolFI71/go-arena)](https://goreportcard.com/report/github.com/VoolFI71/go-arena)

**Go Arena** — это аллокатор памяти со сдвигом указателя (bump-pointer) для Go без внешних зависимостей, созданный для систем с высокими требованиями к задержкам (высоконагруженные HTTP/RPC-серверы, парсеры, игровые циклы, обработка телеметрии).

Стандартный `GOEXPERIMENT=arenas` в Go так и остался экспериментальным. `go-arena` даёт явный жизненный цикл со сбросом за O(1) уже сейчас в двух режимах:

- **On-Heap (`NewArena`, `NewArenaPool`)** — чанки выделяются как `noscan`-срезы `[]byte` в куче Go. Сборщик мусора не сканирует объекты внутри арены, а миллионы мелких аллокаций заменяются на несколько переиспользуемых буферов.
- **Off-Heap (`NewArenaOffHeap`, `NewArenaPoolOffHeap`)** — чанки выделяются напрямую у ОС (`mmap` на Linux/macOS/BSD, `VirtualAlloc` на Windows). Эта память полностью невидима для GC и `GOMEMLIMIT` (**настоящий Zero-GC** для данных; требует вызова `Close()`).

---

## Бенчмарки

Замеры выполнены на **12th Gen Intel Core i5-12450H (Windows/amd64)**. Чем меньше значение, тем лучше.

### 1. Нагрузочное тестирование (Симуляция HTTP-сервера)
Парсинг логов и создание DTO на 1,000,000 запросов (100 воркеров, 5 млн живых объектов в фоне):

| Метрика | Стандартная куча | Go Arena | Результат |
|---|---|---|---|
| Пропускная способность | 53,251 RPS | 104,454 RPS | ~2x быстрее |
| Макс. задержка | 378 мс | 72 мс | ~5.2x ниже |
| p99 Задержка | 5.6 мс | 2.5 мс | ~2.2x ниже |
| Нагрузка на сканирование GC | Высокая | Минимальная (`noscan` / off-heap) | Ровная tail latency |

### 2. Микробенчмарки (1,000,000 операций)

| Операция (1M оп) | Standard Go (Runtime) | Go Arena | Ускорение | Аллокации/Оп (Arena) |
|---|---|---|---|---|
| Выделение структуры | 35.3 нс/оп | 7.5 нс/оп | ~4.7x | 0 |
| Копирование строки | 17.1 нс/оп | 6.5 нс/оп | ~2.6x | 0 |
| Создание Slice (1M длина) | 4,467,774 нс/оп | 7.4 нс/оп | ~600,000x* | 0 |

> *Примечание: `MakeSlice` в Go Arena работает за O(1) (сдвиг указателя без зануления), тогда как стандартный `make` зануляет O(N) байт.

<details>
<summary>Полный вывод бенчмарков (1M операций)</summary>

```
BenchmarkNewObject/Runtime/1000000-12         34          35328644 ns/op        64000062 B/op    1000000 allocs/op
BenchmarkNewObject/Arena/1000000-12          138           7549980 ns/op               0 B/op          0 allocs/op
BenchmarkAllocString/Runtime/1000000-12       78          17134946 ns/op        32000003 B/op    1000000 allocs/op
BenchmarkAllocString/Arena/1000000-12        202           6577214 ns/op               0 B/op          0 allocs/op
BenchmarkMakeSlice/Runtime/1000000-12        241           4467774 ns/op        56000512 B/op          1 allocs/op
BenchmarkMakeSlice/Arena/1000000-12      157475995                7.408 ns/op           0 B/op          0 allocs/op
```
</details>

### 3. Сравнение с конкурентами (`sync.Pool` и `bytebufferpool`)

**256 структур `User` на один запрос (`BenchmarkAllocationCompetitors`):**

| Подход | Время/оп | Байты/оп | Аллокации/оп |
|---|---|---|---|
| `RuntimeHeap` (`new(User)`) | 9,871 нс/оп | 16,384 B/op | 256 |
| `sync.Pool` (пул по объектам) | 3,489 нс/оп | 0 B/op | 0 |
| `GoArenaPool` | **1,921 нс/оп** | **0 B/op** | **0** |

**Конвертация 4 KB `[]byte` в `string` (`BenchmarkBufferCompetitors` в `bench/`):**

| Подход | Время/оп | Байты/оп | Аллокации/оп |
|---|---|---|---|
| `string(payload)` | 1,914 нс/оп | 4,096 B/op | 1 |
| `valyala/bytebufferpool` + `string()` | 1,926 нс/оп | 4,098 B/op | 1 |
| `GoArena` (`AllocBytesToString`) | **40.95 нс/оп** | **0 B/op** | **0** |

Запуск локально:

```bash
# Бенчмарки основного модуля (sync.Pool, пропускная способность, pool vs raw)
go test -run=^$ -bench="Benchmark(AllocationCompetitors|ArenaPoolThroughput|ArenaPoolVsRaw)" -benchtime=200ms -benchmem .

# Бенчмарки с bytebufferpool в подмодуле bench/
cd bench && go test -run=^$ -bench=BenchmarkBufferCompetitors -benchtime=200ms -benchmem .
```

---

## Установка

```bash
go get github.com/VoolFI71/go-arena
```

---

## Примеры использования

### 1. HTTP / RPC сервер (On-Heap `ArenaPool`)
Основной сценарий для короткоживущих данных в рамках одного запроса без ручного вызова `Close()`.

```go
package main

import "github.com/VoolFI71/go-arena"

type UserData struct {
	ID   int
	Name string
}

// Чанк 64 KB, по умолчанию maxRetained = 10 * chunkSize.
var pool = arena.NewArenaPool(64*1024, 0)

func HandleRequest(body []byte) {
	mem := pool.Get()
	defer pool.Put(mem) // Reset за O(1) и возврат в пул

	u := arena.New[UserData](mem)
	u.ID = 1
	u.Name = mem.AllocBytesToString(body)
	// ... работа с u внутри запроса ...
}
```

### 2. Настоящий Zero-GC с Off-Heap пулом (`NewArenaPoolOffHeap`)
Выделяет чанки напрямую у ОС (`mmap` / `VirtualAlloc`) — сборщик мусора Go вообще не видит и не учитывает эту память.

```go
package main

import "github.com/VoolFI71/go-arena"

func main() {
	pool := arena.NewArenaPoolOffHeap(64*1024, 512*1024)
	defer pool.Close() // освобождает всю OS-память пула

	// Опционально: ограничить число простаивающих арен в пуле
	pool.SetMaxIdleArenas(32)

	// TryGet() позволяет явно обработать ошибку выделения памяти ОС
	mem, err := pool.TryGet()
	if err != nil {
		panic(err)
	}
	defer pool.Put(mem)

	buf := mem.AllocBytes(1024)
	_ = buf
}
```

### 3. Слайсы (`MakeSlice` + `Append`)

```go
func DynamicWork(mem *arena.Arena) {
	items := arena.MakeSlice[int](mem, 0, 10)
	for i := 0; i < 100; i++ {
		items = arena.Append(mem, items, i) // растёт внутри арены
	}
}
```

### 4. Однопоточный цикл (`Reset`)

```go
func Worker() {
	mem := arena.NewArena(1024*1024, 0) // Чанк 1 MB
	for i := 0; i < 1000; i++ {
		processIteration(mem)
		mem.Reset() // Сброс курсора за O(1)
	}
}
```

---

## Когда использовать (и когда НЕ стоит)

**Отлично подходит:**
- DTO, AST, распарсенные тела запросов, временные слайсы и строки, живущие только в пределах запроса/батчи/кадра.
- Крупные временные буферы, где зануление стандартного `make([]byte, n)` заметно грузит CPU.
- Сервисы, упирающиеся в `GOGC` / `GOMEMLIMIT` из-за миллионов мелких короткоживущих объектов.

**Не подходит:**
- Для долгоживущих данных, переживающих запрос (их всё равно придётся копировать/сериализовать наружу).
- Для структур с указателями на произвольные объекты обычной кучи (см. *Слепота GC* ниже).
- Когда достаточно простого переиспользования одной структуры через `sync.Pool`.

---

## Правила безопасности (The Safety Contract)

Ручное управление временем жизни памяти требует соблюдения контракта:

1. **Ограничение области видимости**: нельзя сохранять или возвращать указатели, срезы и строки из арены после `Reset()`, `pool.Put()` или `Close()`.
2. **Конкурентность**: `Arena` **не** потокобезопасна. Используйте отдельную арену на горутину либо берите арену через `ArenaPool`.
3. **Слепота GC (Нельзя хранить heap-указатели внутри арены)**: память арены не сканируется сборщиком мусора. **Никогда** не сохраняйте в структурах арены указатели на объекты из обычной кучи Go (`&MyStruct{}`): GC не увидит эту ссылку и может собрать объект раньше времени. Указатели/строки/слайсы, созданные внутри той же арены, безопасны, пока жива арена.
4. **Незанулённая память (`Reset()` НЕ очищает байты)**:
   - `AllocBytes(n)`, `New[T]` и `MakeSlice[T](a, len, cap)` с `len > 0` после сброса возвращают память с остаточными байтами от прошлого цикла.
   - Обязательно инициализируйте **все** поля структуры (особенно `string`, слайсы, указатели и опциональные поля) и перезаписывайте байтовые буферы до чтения или отправки клиенту.
5. **Освобождение Off-Heap памяти**: всегда вызывайте `Close()` у off-heap арен (`NewArenaOffHeap`) и пулов (`NewArenaPoolOffHeap`), чтобы вернуть виртуальную память ОС.

---

## Справочник API

### Конструкторы и типизированные аллокаторы
- `NewArena(size, maxRetained int) *Arena` — on-heap арена (`maxRetained <= 0` -> `10 * size`).
- `NewArenaOffHeap(size, maxRetained int) (*Arena, error)` — off-heap арена на памяти ОС (`mmap` / `VirtualAlloc`).
- `New[T any](a *Arena) *T` — выделяет выровненное место под `T` внутри арены (после `Reset` память не зануляется).
- `MakeSlice[T any](a *Arena, length, capacity int) []T` — создаёт типизированный срез в арене.
- `Append[T any](a *Arena, slice []T, items ...T) []T` — расширяет срез внутри арены при нехватке `cap`.

### Методы `*Arena`
- `AllocString(s string) string` — копирует байты строки в арену.
- `AllocBytesToString(b []byte) string` — копирует `[]byte` в арену и возвращает `string`.
- `AllocBytes(n int) []byte` — выделяет `n` сырых байт в арене.
- `Reset()` — сбрасывает курсор за O(1) и подрезает чанки свыше `maxRetained`.
- `Close() error` — освобождает память ОС у off-heap арены (no-op для on-heap).
- `UsedBytes() int` — возвращает объём занятых байт в текущем цикле.

### `*ArenaPool`
- `NewArenaPool(chunkSize, maxRetained int) *ArenaPool` — потокобезопасный on-heap пул на базе `sync.Pool`.
- `NewArenaPoolOffHeap(chunkSize, maxRetained int) *ArenaPool` — потокобезопасный off-heap пул с ограничением числа простаивающих арен.
- `Get() *Arena` / `TryGet() (*Arena, error)` — получение арены из пула.
- `Put(a *Arena)` — сброс и возврат арены в пул (с проверкой режима и флага `Close`).
- `SetMaxIdleArenas(n int)` — ограничение максимума простаивающих off-heap арен.
- `Close() error` — освобождение всех простаивающих арен off-heap пула.
- `MetricsSnapshot() PoolMetricsSnapshot` — атомарный снимок `TotalCapacityBytes`, `ActiveArenas`, `GetCount`, `TotalUsedBytes`.

---

## Архитектура

- `Arena` хранит срез чанков (`[][]byte`), кэшируя указатель начала, конец текущего чанка и курсор смещения в hot-полях.
- On-heap чанки создаются через `make([]byte, size)` (`noscan`), off-heap — напрямую через системные вызовы ([`mem_unix.go`](mem_unix.go) / [`mem_windows.go`](mem_windows.go)).
- `Reset()` сбрасывает курсоры за O(1) и сохраняет чанки в пределах `maxRetain`.
- Публичные сигнатуры API зафиксированы в [`api_contract_test.go`](api_contract_test.go).

## Стабильность API и лицензия

- Текущий статус: **v0** (pre-1.0, SemVer).
- Лицензия: **MIT** ([LICENSE](LICENSE)).
