# State

The state package, `github.com/awslabs/operatorpkg/state`, keeps a cluster's
objects in stores. A store is a map from a key to an entry, and an entry
describes one object:

```go
type Entry[O, D any] struct {
    Object  O // what the entry is about
    Derived D // fields computed from other stores, and the holds among them
}
```

| | Object | Derived |
|---|---|---|
| What | an API object, or a Go type the consumer defines | values computed from other stores, such as the pod requests on a Node; and what the consumer decided and is still doing, held on them, such as a node marked for deletion |
| Written by | the informer and the overlay; a feed; nothing, for an entry of a key alone | the `DerivedField`s built into the store, and the holds `Reserve`, `Set` and `SetAt` make on them |
| Consistency | an entry reads as one version | each field may lag the object and other stores, and converges; each has a version that moves when a commit changes it |

A decision that completes with one write, such as a taint, is a fact: it's
written to the object, and the overlay serves it as soon as the write returns.
A decision that takes a while to come true, and that other decisions count
meanwhile, is a hold: a provisional contribution in `Derived`, in place of the
one its object will make. See [Holds](#holds). A record of a decision that
nothing admits against is a held-only field, or the object of a plain
`NewStore` store fed by its one writer. See [Handles](#handles).

The package knows no object kinds: outside its `_test` files, it and its
subpackages import no kind's API types, such as `k8s.io/api/core/v1`. Its
examples, here and in its godoc, use Pods, Nodes and PVCs as illustrations
only.

## Layout

- **`state`** holds the primitives: `Entry`, `Store` and `Reader`
  (`NewObjectStore`, `NewStore` and their options), the `DerivedField`s
  (`DerivedFieldOf`, `DeriveFromSelf`, `Contribution`) of a `Subset`
  (`SubsetOf`, `ObjectSubset`, or the source's `Reader` for the whole entry),
  the field
  handles and versions (`Field`, `VersionOf`), the shared contributions `Sum`, `Value`, `Resources` and `Keyed`
  (of a persistent `Map`), the index descriptors (`IndexOn`, `LabelIndexOn`),
  the selectors (`GenericSelector`), the holds (`HoldableField`, `Holds`,
  `Hold`), the sources `Reader.Source` and `Wake`, the startup gate (`Gate`,
  `WithGate`), and the helpers over a `List`: `Objects` and `Where`.
- **`state/statetest`** checks a `Contribution`'s laws
  (`ExpectContribution`, `ExpectContributionWith`), holds `Objects`, fake
  informers a test fills in place of the API server's watches, under a real
  overlay client, `Notified`, which follows a store's `Source` for a spec,
  and what a spec asserts with: `Keys`, the keys of a `List`, and
  `DerivedOf(reader, key)`, a key's `Derived` fields,
  whether or not its object has arrived. Its implementation, but for `Keys`
  and `DerivedOf`, is in `state/internal/statetest`, which the state package's
  own tests import, since they can't import a package that imports state.
- **`state/overlay`** holds `overlay.Client`, the read-after-write client: its
  reads include its own writes before the informer delivers them.
- **`state/gen`** (`state/cmd/state-gen`) writes `zz_generated.state.go` from
  the `+state:` markers. See [state-gen](#state-gen).
- **`state/lint`** holds the `statelint` analyzers. See [Lint](#lint).

A consumer builds its stores from these in packages of its own, exports their
`Reader`s and handles, never a raw `*Store`, and documents its layout in its
own repository.

## Stores

There are two kinds of store. They differ only in where the object comes from:

| Store | Made with | Object | Written by |
|---|---|---|---|
| object store | `NewObjectStore[K, S, D](from, g, opts...)`, joining the gate `g` (nil panics), with `WithFilter(func(S) bool)`, `WithClock(clk)`, `WithIndex(idx)` and `WithDerived(df)` | the newest version of each object of kind `S` that `from` holds, keyed by its name for a `string` `K`, and by its namespaced name for a `types.NamespacedName` `K`; any other `K` panics | `from`: the overlay client's `*overlay.Source` for the kind, or nil for a kind the client doesn't overlay, which holds nothing and is synced; in a spec or a benchmark, `statetest.Objects`' |
| store | `NewStore[K, O, D](opts...)`, with `WithClock(clk)`, `WithEqual(func(a, b O) bool)`, `WithIndex(idx)` and `WithDerived(df)` | a Go type a feed reports, or the zero `O` for an entry that exists only by its contributions | `Feed`, and the `DerivedField`s built into it, whose contributions, holds among them, keep an entry |

- **A store is complete once built.** Its indexes (`WithIndex`) and
  `DerivedField`s (`WithDerived`) are built in with it, indexes first, so
  nothing attaches later or is backfilled. Each holds no state, so it can be
  built into many stores, into each once.
- **An entry exists while it has an object, or, in a `NewStore` store, a
  contribution.** An object store's entry drops when the informer deletes the
  object, or a new UID replaces it under the same name. A `NewStore` store's
  entry exists while a feed reports its object or a `DerivedField` or a hold
  contributes to it, and drops once neither does. An entry of a key alone,
  such as a synthetic cluster-wide entry, has the zero object, so its store's
  `O` is `struct{}` and its readers read its key.
- **Holds drop with their target entry.** A new object under an old name
  starts with no holds. See [Holds](#holds).
- **`Derived` waits for its object.** Contributions to a key whose entry
  doesn't exist, such as the pods bound to a Node the store hasn't seen yet,
  are kept, and the entry has them once its object arrives. `Get` returns
  them with `false`; `List` and `Source` see only entries that exist.
- **A `NewStore` object is a plain Go type**, never a `client.Object`:
  `NewStore` of a `client.Object` panics at construction, since an API
  object's store is an object store, so a `NewStore` object never reaches the
  API server.
- **A store's entries never change once stored.** A reader takes no lock and
  can keep what `Get` and `List` return. Every write takes the store's one
  lock, and notifies once the lock is released.
- **An object store applies the newest version of an object on each
  notification.** On every key its source notifies, from an informer event, a
  write or a delete, it reads that object's newest version and commits it, or
  drops the entry once it's gone, then reads again and repeats until what it
  read is what it committed, so a read from before a removal that commits after
  it is undone by the read that follows, visibly: subscribers see its commit and
  then the removal. `overlay.Source` returns the newer of the cache's object and
  the client's own write, and hides an object the client deleted until the
  informer's store drops it. A `Delete` decides from the server's response: a
  response being deleted with finalizers or a grace period remains in storage,
  and is recorded as the client's write; any other outcome removed the object,
  which is hidden by the UID of the object passed to `Delete` or, for a stub
  object naming only the key, of the newest version the client reads. A newer
  resourceVersion wins, within one UID and across UIDs under one name. A removed
  UID is kept in the store's `gone` set while the source still holds it, so a
  stale read of it loses.
- **Every kind a store follows is overlaid**, so notifications come only from
  the overlay, after it has updated. The consumer overlays each kind on its
  client (`overlay.New`, `Client.Overlay`). An object store holds the
  informer's own objects, or the overlay's copy of a write until the informer
  delivers its own.
- **A store holds every object of its kind.** A `DerivedField`'s zero key does
  the filtering. `WithFilter` is for a kind whose readers would all have to
  filter, or whose objects cost memory to hold, measured first.
- **An object store is a manager runnable.** `Start` waits for its source to
  sync, then applies every key the source holds. A store whose source has
  synced when it's built applies them then. `Start` of a `NewStore` store
  panics: it has no source.
- **A feed upserts one entry with `Feed(key, obj)`.** `Feed` with the zero
  object drops the object, and the entry with it unless something contributes
  to it. An object equal to the one held, by `WithEqual`'s func or else
  `reflect.DeepEqual`, writes and notifies nothing: an `O` whose values
  reflection mustn't walk, such as one that caches its own `String`, takes
  `WithEqual`. `Feed` of an object store panics: its source feeds it.
- **`Reader`** is a store's read-only handle: `Get`, `List`, `Synced` and
  `Source`, a controller's one way to follow a store. A consumer exports
  Readers. See [Reading](#reading) and [Reacting](#reacting).
- **`Synced`** is true once an object store's source has synced and it has
  applied every key the source held then, and every `DerivedField` built into a
  store has applied its source. A `NewStore` store no `DerivedField` writes is
  synced from the start.
- **`Source` is the only way to follow a store.** A store notifies each change,
  `Change{Key, Old, New, Existed, Exists}`, once its lock is released, to what
  follows it inside the state package: the `DerivedField`s from it and each
  `Source` a controller starts. The subscription under them is unexported. A
  controller wakes on a `Source`, and a record about an object is a held-only
  field of its entry (a `HoldableField` no `DerivedField` writes), which goes
  with the entry, so nothing drops it: a writer that read-modify-writes one
  under concurrent writers sets it at the version it read (`SetAt`). A spec
  outside the state package that counts or checks a store's changes follows its
  `Source` with `statetest.Notified` and reads the entry each request names, or
  a `Wake` of it for a store keyed by neither a name nor a
  `types.NamespacedName`.
- **`Close`** stops what keeps a store current or holds a timer on it, and
  everything that follows it: an object store stops following its source, each
  `DerivedField` built into the store stops following its source, after which
  the holds against it don't expire, and the store's expiry timer stops. It
  drops every subscriber, so each `DerivedField` from the store and each
  `Source` a controller started sees no change from it again, wherever it was
  built, and a `Source` started on a closed store sees none. The entries stay
  as they were. It's idempotent. The consumer closes every store it built once
  its manager stops.
- **Only a change of a key's entry makes the `DerivedField`s from a store
  recompute it**: a value never reads another store, so nothing else moves it.
  See [Keeping values pure](#keeping-values-pure).

### Index

- **An index is a package-level descriptor, built into its store.**
  `var ByNode = state.IndexOn(values)` describes an `*Index` of a store's
  entries by the values `values(k, entry)` returns, of any comparable type,
  such as the pods by the Node they're bound to, which
  `state.WithIndex(ByNode)` builds into a store, as it does `LabelIndexOn`
  (for `MatchingLabels`). `values` runs
  under the store's lock on every change of an entry, so it's pure and cheap,
  like a contribution; a value it returns twice indexes the key once.
- **Only entries that exist are indexed.** An entry that stops existing leaves
  every value, and `Derived` waiting for its object is not indexed. A `List` of
  an index the store wasn't built with panics.
- **Matching a field is the index's `List`.** `idx.List(store, v, opts...)`
  returns the entries of `store`, a `Reader`, indexed under `v`, in the order
  they came to it, where the client would take `client.MatchingFields`:
  `ByNode.List(pods, name)` is the pods bound to the Node `name`. It reads
  `v`'s keys without a lock, as each value's keys are replaced, never changed,
  on a write, then `Get`s each, so it skips a key whose entry has since gone.
  It takes `state.WithoutHolds()`, as a Reader's `List` does, and returns the
  store's own objects, as it does. An entry that changed since the keys were read may no longer return
  `v`, so a reader re-checks it.
- **A reader that wants an order sorts.** An index keeps no order of its
  own, so a reader that wants one, such as instance types by name, sorts what
  `List` returns.
- **A write that moves no value moves nothing.** Values equal to the ones an
  entry is indexed under, as from a write of its `Derived` that its values
  don't read, are compared and dropped, so the index's keys stay as they were.
- **An index relates many objects to one key.** Export one as
  `<Store>By<Thing>`, such as `PodsByNode`, and keep an index only the
  consumer's own state package reads unexported.
- **Index by a value that holds few keys where you can.** A value's keys are a
  slice up to 64 keys, which a write that moves a key into or out of it copies,
  and a persistent `Map` beyond, which a write copies O(log n) of, so a value
  many keys share costs each write O(log n) rather than the size of the value.
  The `Map` holds the order each key was added in, and the first `List` of each
  version of it flattens its keys to a slice in that order, which later
  `List`s of the version share, so a `List` reads the entries in the order the
  store wrote them, as a slice's does: in hash order it would visit them at
  random in memory, which costs a `List` that copies 100 pods 70% more. An
  ordered index keeps every value's keys in a slice, in order, so its writes
  cost the size of the value. Where a reader reads a finer value anyway, index
  by it, such as the pods by namespace and Node for a reader that reads a
  namespace Node by Node.

## Writers

Each part of an entry has one kind of writer:

- **`Object`**: the informer and the overlay, for object stores; the feed, for
  `NewStore` stores.
- **`Derived`**: the `DerivedField`s built into the store, and the holds
  `Reserve`, `Set` and `SetAt` make on them, and nothing else.

Data read with I/O lives in its own store, keyed by its own object, and drops
with that object: such as a PVC's resolved driver in a `NewStore` store a
controller feeds (`Feed`, and `Feed` of the zero object once the PVC is gone),
with the I/O outside the store. A `DerivedField` carries it to the stores that
use it.

## DerivedField

`state.DerivedFieldOf(source, key, contribution, field, opts...)`
returns a `*DerivedField` that keeps one field of a store's `Derived` fields up
to date from the subsets of another store's entries: each source entry
contributes `contribution(k, t)`, of its subset `t`, to `field` in the
`Derived` fields of each key `key(k, t)` returns in the store
`state.WithDerived(df)` builds it into, whose key and object types `field`
names. `field` is the field's generated handle, a `state.Field` or a
`state.HoldableField` (a `state.FieldHandle[K, O, D, F]`): `Fields.Pods`. `source` is the part of the
source entry the key and contribution read (see [Subsets](#subsets)):
`state.ObjectSubset(store)` for the object alone, a `SubsetOf` for less, and
the store's `Reader` itself for the whole
entry. `state.DeriveFromSelf(subset, key, contribution, field, opts...)` is the
same of the store it's built into, of what its `subset`, a `func(K, Entry) T`,
picks out of its entries. `opts` is `OnExpire`.

**One field per `DerivedField`.** `field` names one top-level field of the
`Derived` fields, never the fields themselves nor a field nested in another,
as a handle can only: each field has its own `DerivedField`, so each
recomputes, compares and ends holds on its own, and one that reads only the
object is of `state.ObjectSubset` though another field of the same source
isn't. A single cluster-wide value is a named field of a synthetic entry's
`Derived`, never a store of its own. Values one contribution computes together
stay one struct field. The contribution is a type `C` that implements
`state.Contribution[F, C]`, over the field's type `F`, not the whole `Derived`:

- `Update(field, prev)` returns the field with the receiver contributing in
  place of `prev`, the zero `C` when the source is new to the key. The zero
  receiver takes `prev` out: the library removes a contribution `c` with
  `zero.Update(field, c)`.
- `Equal(other)` reports whether `Update` would leave the field the same
  holding the receiver or `other`, so that a recompute that changed nothing
  costs a comparison and no write. A false equal loses an update; a false
  unequal only costs a write.
- `Covers(provisional)`, for holds: see [Holds](#holds). All three are required.

**`key` returns one key or a set of keys** (`state.KeysOf`): a `func(K1, T)
K2`, a `func(K1, T) []K2`, whose keys count once each however often it returns
them, or a `func(K1, T) GenericSelector[K2]` (see
[GenericSelector](#genericselector)). A single key is a set of one, and the
zero key the empty set.

**A `DerivedField` dispatches every change to `Update`:**

- a source new to a key gets `next.Update(field, zero)`;
- a changed contribution to the same key gets `next.Update(field, prev)`;
- an equal contribution gets nothing: no write and no notification.
  Contributions compare with their `Equal`;
- a source that moves gets `zero.Update(field, prev)` at the old key, then
  `next.Update(field, zero)` at the new one;
- a source that is gone, or whose key is zero, gets `zero.Update(field, prev)`
  at its old key;
- keyed by a set, a key in both the old and the new set gets
  `next.Update(field, prev)`, one only in the old `zero.Update(field, prev)`,
  and one only in the new `next.Update(field, zero)`, all committed once under
  the target's lock, so a subscriber sees every key of the recompute changed.
  The contribution laws are those of one key.

**The zero key contributes to nothing**, such as an object being deleted that
stops counting. A singleton entry keys by a non-zero value.

**A `DerivedField` whose key and contribution read only the source's object is
of `state.ObjectSubset(store)`**, such as a Node's labels: it recomputes only
when the object changes, so a change of the entry's `Derived`, such as a pod
binding to the Node, costs a comparison. The source's object type is
comparable, as a pointer to an API object is.

**A `DerivedField` whose key or contribution reads the entry's `Derived` fields
is of the store's `Reader`**, the whole entry, which a `DerivedField`
doesn't compare: it recomputes the source on every change and touch, as an
entry moves on nearly every change, and keeping a committed record to compare
with costs more than the recomputes it saves. Every derived field still names
the subset it reads, and one that reads less takes a narrower subset.
`Entry.Equal`, the same object as the store applied it and every `Derived`
field at the same version (see [Versions](#versions)), compares two entries
without comparing any object or field.

### Subsets

A **Subset** is the part of one store's entries that a reader depends on:
`state.SubsetOf(store, fn)`, whose `fn(k, entry)` returns a `T` with an
`Equal(T) bool`. It's tied to its store by type. A sketch, of pods onto their
Node's usage, reading the sizes of the PVCs they mount, which a `DerivedField`
of the PVCs carries onto each pod's own entry:

```go
type podSubset struct {                                    // what the key and the contribution read of a pod
	Node  string
	Sizes state.Map[types.NamespacedName, volumeSize]    // carried by the PVCs' DerivedField onto the pod
}
func (p podSubset) Equal(o podSubset) bool { return p.Node == o.Node && p.Sizes.Equal(o.Sizes, volumeSize.Equal) }

pods := state.SubsetOf(podStore.Reader, func(_ types.NamespacedName, e PodEntry) podSubset { ... })
volumes := state.DerivedFieldOf(pods,
	func(_ types.NamespacedName, p podSubset) string { return p.Node }, // key, of the source subset
	func(_ types.NamespacedName, p podSubset) volumeUsage {             // contribution, of the source subset
		var u volumeUsage
		for _, size := range p.Sizes.All() {
			u.size += int64(size)
		}
		return u
	},
	Fields.Usage)
nodes := state.NewObjectStore[string, *corev1.Node, NodeDerived](from, g, state.WithDerived(volumes))
```

- **`key(k, subset)` and `contribution(k, subset)` see only the source
  subset**: `key` is a `state.KeysOf`, one key, a set or a `GenericSelector`.
  Everything the `DerivedField` commits follows from the subset.
- **A subset that reads a `Derived` field reads it as it is**, `e.Derived.X`,
  which a `+state:equal` struct compares by the field's own rule: a persistent
  `Map` by identity, so a write of the entry's other fields compares a word.
- **A subset reads no other store.** What a source needs of another store's
  entries a `DerivedField` of that store carries onto the source's own entry,
  keyed by a `GenericSelector` of the sources that read it, as the PVCs' sizes
  above, so the other store's change reaches the source as a change of its own
  entry, one hop later. A relation of a source to entries it can't name is a
  `GenericSelector` from the other side, as each DaemonSet contributes to the
  Nodes it schedules to.
- **A source change runs the source subset.** A change of an entry that existed
  and still does, whose subset before and after is equal, is skipped from the
  change alone, as an `ObjectSubset` skips one that leaves the object as it
  was. Any other compares the subset of the slot it reads with the one the
  committed contribution was computed from, without a lock: an equal one runs
  no key and no contribution, commits nothing and notifies no one. A commit is
  refused unless the source's slot is still the one it read, and a commit
  rechecks the slot once it has stored what it compared against, so a change
  that compared against the record before it is applied again. The committed
  record is the subset it was computed from, kept under the target's lock for
  a source the target keeps a slot for, a real record or a hold, so a commit
  allocates nothing, a source that contributes nothing, such as a terminal pod,
  keeps nothing, and no version of a source entry outlives the store's
  replacing it, whichever of its fields a change moves. An unequal
  subset recomputes the key and contribution and commits them, comparing the
  contribution with its own `Equal`. A sweep's touch, which changes nothing, is
  compared with the committed record rather than skipped from the change
  alone, so the sweep has applied its key by the time the store reports
  synced, even while the change that moved the subset is still being notified
  on another goroutine.
- **`state.ObjectSubset(store)` is the Subset that is the object**,
  `state.Object[O]`, compared by identity, so a change of the entry's
  `Derived`, or a touch a sweep makes, is equal.
- **A store's `Reader` is the source of the whole entry**, which a
  `DerivedField` recomputes on every change and touch without comparing.
- **Holds are a field's, in one store.** A `+state:holds[,source=<KeyType>]`
  field's handle is a `state.HoldableField[KS, K, O, D, F]`, whose type `F` is
  its own `Contribution[F, F]` and whose `KS` is its holds' source key type,
  the store's own `K` unless `source=` names another, such as pods' names for
  holds on a Node's entry. `field.Holds(store)` returns its
  `*state.Holds[KS, K, O, D, F]` in that `*Store`, for writes: `Reserve`,
  `ReserveEach`, `Set`, `SetAt` and `Release`, each of a source of
  key type `KS`. The field has one claimant per store: a second `Holds` of it
  panics. Its writer claims it once, in its controller's `Register`, and builds
  the handle it writes through over the claimed `Holds`; a field with several
  writers is claimed once where the consumer builds its stores, and handed to
  each. Any number of `DerivedField`s may also write it. A hold counts in
  place of its source's real contribution from the first of them, in
  construction order, from a source keyed by `KS` contributing an `F`, which
  covers it and whose source object it binds to by UID; with none, a field of
  the store's own `K` is held-only for its holds, and one of another `KS`
  panics. A source's hold is checked on each commit of it: a change that leaves
  its subset Equal moves no contribution, so it is skipped as any is, while its
  touch or redone commit skips the comparison and commits, and the hold ends
  on the commit whose real contribution covers it or when its object goes.
- **A field no `DerivedField` writes is held-only**: only what's `Set` under
  the entry's own key sets it. A record about an object lives in one, such as
  what a metrics controller has seen of a pod: it goes with the entry, or
  another UID, with no subscriber, mutex or UID check of its writer's. A
  writer whose next value reads the current one is the field's one writer per
  key, such as a reconcile of the object, or writes it with `SetAt`.
- **`Set(source, keys, value, ttl, admit) (refused, ok)`** admits and holds as
  `Reserve` does but returns no `Hold`: it ends by `Release(source)`, its TTL,
  or with the source object it was `Set` for, never passing to one that appears
  or replaces it, where a `Reserve` binds to the first object that appears. Its
  writer ends it by its source, so values that replace each other need no
  handles, and statelint's `holds` rule has no `Hold` to follow.
- **`SetAt(version, source, keys, value, ttl, admit) (refused, ok, err)` is a
  read-modify-write**: `Set` of a value computed from the field as read at
  `version`, `state.VersionOf(e, field.Field)`. If the field's version in the
  entry of any of `keys` has moved since, it's rejected with a
  `*state.Conflict`, holding nothing; it doesn't retry. The caller rereads and
  decides: recompute and `SetAt` again, such as to append to a record, or drop
  the write, when the other writer already made its effect.

### Versions

Every top-level `Derived` field has a version, which the store stamps on the
commit that changes it, whoever wrote it: a `DerivedField`'s contribution, or a
`Reserve`, `Set`, `SetAt` or `Release`. Every write of a field goes through the
store, so the version is exact.

- **A field's version moves exactly when a commit changes it.** A contribution
  `Equal` to the one before writes nothing, so it moves nothing; a commit that
  writes a field moves it only if the field's `FieldAt` `equal` says it
  changed. A write of the entry's object, or of its other fields, leaves it. A
  `FieldAt` of a nested or promoted field panics: a field that needs a version
  is top-level.
- **A version never repeats within its store**, even across the entry going
  and coming back: the store's one counter gives each object it applies, and
  each field a commit changes, the next. A field no commit has changed reads
  version 0.
- **A field is named by a package-level handle**, a `state.Field[K, O, D, F]`
  of the store of `K` and `O` whose `Derived` fields are a `D`:
  `FieldAt[K, O](slot, name, ptr, equal)`, which state-gen emits in a
  `+state:derived` struct's `Fields`, `equal` from the `+state:equal` rules
  rather than reflection. It's the one way to name a field: a `DerivedFieldOf`
  or `DeriveFromSelf` takes it, and a held field's `HoldableField` embeds one.
  Read the field itself from `e.Derived`.
- **Read a version with `state.VersionOf(e, field)`**, and a held field's with
  `state.VersionOf(e, held.Field)`. A read allocates nothing.
- **The versions live beside `Derived`, in the entry**, an unexported slice
  indexed by each field's slot, shared and never changed as `Derived` is, so a
  read of one is an index, and a commit that changes one copies the slice. A
  slot is per `Derived` type, not per store: its handle supplies it.

### GenericSelector

A **GenericSelector** is a source's reference to target entries resolved
through the target store's indexes, for a relation decided by a predicate
rather than by a key, such as a DaemonSet's Nodes. `Containing` and
`MatchingLabels` make one, and there is no other kind: its methods are the
package's own. A `DerivedField`'s key may return one,
`func(K1, T) GenericSelector[K2]`; a nil selector contributes nothing. A key or
a key set stays the fast path, with no registry.

- **A selector registers on terms**, each one value of one index of the
  target store: a `Containing` on its value, a `MatchingLabels` on its labels'
  keys and values and on every value of each index its filter `Reads`.
- **The selector resolves at commit**, under the target's lock, and the
  `DerivedField` registers the source on its terms. A source whose selector
  stays equal keeps its keys; one that changes resolves anew, and its old and
  new keys are dispatched as a set key's are.
- **A target write that moves an entry into or out of a term** re-checks the
  written key alone for each source registered on it, O(1) per source, in the
  same commit as the write, so a new target is counted the moment it's stored.
- **A write builds the terms of only the indexes a selector registers on.** The
  store counts the terms its selector `DerivedField`s register, by index, so a
  write that moves an entry under an index no selector reads touches nothing
  and allocates no terms.
- **A `Containing` source's record shares its index's keys.** Its keys are
  the index's own set under its value, never changed once stored, and a touch
  takes the index's set as of the write, moving the contribution at the written
  key alone, so a value many targets hold holds them once, in its index, not
  again in each source's record.
- **Constructors:** `Containing(idx, v)` (the reverse lookup: entries
  whose values in idx include v) and `MatchingLabels(labelIndex, filter,
  selectors...)` (ORed `labels.Selector`s through a `LabelIndex`'s postings,
  post-filtered by a `LabelFilter`: `Matches(key, entry)`, such as tolerations
  against taints, `Reads() []any`, the `*Index`es of the store whose values
  `Matches` reads, and `Equal`).
- **A `LabelIndexOn` index** keeps postings only for the label keys a
  registered selector references, built on the first reference and dropped with
  the last.
- **A hold follows its source's selector**: a source edit or a target write
  that changes what a held source resolves to moves the hold from the keys it
  leaves to those it joins, without admitting it again. A hold for a source
  not yet in its store keeps the keys `Reserve` was given until the source
  appears, when its selector takes over.

### Shared contributions

A field is written through a shared contribution wherever one fits, so a
contribution's arithmetic is written and tested once:

| Contribution | Field | `Update(f, prev)` | The zero receiver, removing `prev` |
|---|---|---|---|
| `state.Sum[N]` | `N`, a number, a sum | `f + (N - prev.N)` | `f - prev.N` |
| `state.Value[V]` | `V`, a join's value | `V` | the zero `V` |
| `state.Resources` | `corev1.ResourceList`, a sum by quantity | `f + r - prev`, without zeros | `f - prev` |
| `state.Keyed[K, V]` | `state.Map[K, V]`, one key per source | `f` with `Key` set to `Value` | `f` without `prev`'s key |

- **A `Sum` adds into one field from many sources**, such as each Node, a
  `state.Sum[int]{N: 1}`, into a cluster-wide count: `state.CountOne` is that
  contribution, of any key and subset, and `state.CountIf(flag)` is the count
  of a flag. `N` is any integer or float type.
- **A `Resources` adds a resource list into one from many sources**, such as
  each pod's requests into its Node's, by quantity: a resource that sums to
  zero is dropped, and a sum of nothing is nil. Its `Update` returns `f` itself
  when `prev` is equal, so an unchanged source allocates nothing.
- **A `Value` keeps the laws only while each key has at most one
  contributor.** It's for a join, such as a Node onto the entry of the object
  that owns it: a second source contributing to the same key overwrites the
  first, and the first to leave zeroes what the other still contributes. Never
  fold many sources into one key with it. A `Value` compares with `V`'s own
  `Equal` when `V` has one, such as one comparing maps by reference rather
  than walking them, and with `reflect.DeepEqual` otherwise. A `V` that reads
  the same but compares unequal, such as a quantity in another form, costs a
  write.
- **A `Keyed`** keeps the laws while each key of the `Map` has at most one
  contributor, as a source's own store key is.
- **A contribution of the consumer's own** writes each of its fields through
  one of these where one fits, and keeps in its own methods only what is the
  consumer's, such as a `Covers` that counts a resource besides the list.

### Writing a contribution

- **A contribution to one field is a shared contribution** and needs no type
  of its own.
- **A contribution to a struct field is a named type over its struct**, which
  its `DerivedField`'s `field` names. Its `Update` writes each field of the
  struct through a shared contribution: `f.Pods = p.pods.Update(f.Pods,
  prev.pods)`, so its zero value removes `prev` part by part. A contribution
  can carry what isn't in its field for its `Covers`, beside what it writes. It
  stays small, since a `DerivedField` keeps one per source in a map, which
  holds a record over 128 bytes in an allocation of its own: keep flags, and
  turn them into a `state.CountIf` as you write them.
- **A standard contribution is generated**: state-gen writes the methods of a
  struct marked `+state:contribution=sum|value|latest`. A held field, whose
  type is its own contribution, is a generated `sum` or `value` struct, since
  a shared contribution's `Update` folds into another type.
- **A custom fold is kept only where neither fits**, with the reason in its
  comment.
- **`Update` is correct on a zero receiver.** A contribution carries only its
  value; the `DerivedField`'s `key` supplies the key it counts at. Whatever
  `Update` needs to take `prev`'s part out stays in the contribution's value
  and is read from `prev`, never from the receiver or the `DerivedField`'s
  source key: a pod's contribution holds its pod's key, and takes `prev`'s part
  out by `prev`'s key and puts the receiver's in by its own.
- **Every contribution satisfies the laws:** `zero.Update(field, zero)` is
  `field`; `zero.Update(c.Update(field, zero), c)` is `field` again; and
  `c.Update(field, prev)` equals `c.Update(zero.Update(field, prev), zero)`.
  `statetest.ExpectContribution` checks all three, running the zero `Update` on
  every contribution it's given, which catches one that reads its own fields as
  the receiver, or `ExpectContributionWith` for fields that `equality.Semantic`
  can't compare. The shared contributions are checked once, in the state
  package; a named contribution is checked in its package over its field's
  type; a generated one is checked by state-gen's golden tests, not again in
  its package.
- **A sample is chosen at read time from an index**, such as a DaemonSet's
  newest pod, rather than kept in a field, which would have to choose it again
  whenever it leaves, unless a field that depends on history fits: a
  `+state:contribution=latest` keeps the newest sample, which a newer one
  replaces and whose removal keeps it until one arrives, so each `Update` is
  O(1). It breaks the recount law, so its doc comment says so, and its own law
  spec stands in place of the recount.
- **A contribution returns a new field and leaves the one it gets intact.** It
  copies a map or slice before changing it. `Update` runs under the target's
  lock, so it never blocks and never does I/O.
- **Every contribution implements `Equal`**: one of comparable fields compares
  with `==`, and one holding maps or quantities compares its fields with
  theirs, so an unchanged contribution costs a comparison and nothing else.
- **Fields are small, and none is a collection that grows with the cluster.** To
  relate many objects to one key, index them by it (`IndexOn`).
- **A join is a `DerivedField` of a `Value` onto an entry**, such as a Node,
  with its usage, onto the entry of the object its owner reference names.
- **Every derived field has a reader.** A field with no reader is deleted with
  its `DerivedField`. A `DerivedField` computes a field a reader reads; waking
  a controller on part of an entry is a narrowed `Source`'s job, which wakes on
  a held field's held and unheld values alike, so no field duplicates a held
  one without holds to be woken on.

### Keeping values pure

`key`, `contribution` and `field` run on whatever goroutine changed the source,
with no request behind them.

- **They read the source subset**, and configuration captured at
  construction.
- **A value that depends on another store's entries** reads them from its own
  entry, where a `DerivedField` from that store, keyed by a selector that
  resolves to the sources that read it, carries them: a pod's volume usage
  reads its PVCs' drivers from its own `Derived`, which a `DerivedField` from
  the PVC store carries to the pods whose mounted claims contain each PVC
  (`Containing`), one hop before the pod's usage reaches its Node. Each field's
  `Equal` stops a change that moves nothing it reads from writing it. A value
  that reads what another store contributes to its own entry needs nothing
  more: the other store's change reaches it as a change of its entry.
- **A key that depends on another store's entries** is a `GenericSelector`,
  which the commit resolves under the target's lock, and a target write that
  moves a term it registered re-checks, in the same commit.

## state-gen

`state/cmd/state-gen` runs `gen.Generate` on the packages it's given and writes
`zz_generated.state.go` in each, from the `+state:` markers in type doc
comments (and `+state:holds` on a field). Its bytes depend only on the
package's source and its dependencies', so a verify step can diff a rerun.
`state/gen/testdata/golden` shows each marker; `state/gen/testdata/errors` each
error.

- **A run reads another package's markers, never its generated file.** A field
  of a type marked in another package, `+state:equal` or
  `+state:contribution`, compares by its generated `Equal`, and a held field of
  one's `+state:contribution` into itself is its own `Contribution`, whether
  that package is in the same run or a dependency whose generated file is
  missing or stale. So one run of many packages writes what a run of each
  writes, in any order.

- **`+state:equal`** on a struct generates its `Equal`, field by field,
  cheapest comparisons first: `==` for comparable fields, a field's own
  `Equal`, or a collection's elements by theirs.
- **`+state:derived:key=K,object=O[,store=Name]`** on a `Derived` struct
  generates the aliases of its store's types, `Entry`, `Reader` and
  `Store`, and its `Fields`, a `state.Field` per field by slot
  (`FieldAt`), compared as `+state:equal` compares. `store=` is needed only in
  a package of more than one, and prefixes the names (`NodeEntry`,
  `NodeFields`).
- **`+state:holds[,source=<KeyType>]`** on a field of a `+state:derived`
  struct, whose type is its own `state.Contribution`, makes its handle in
  `Fields` a `state.HoldableField` (`HoldableFieldAt`), whose `Holds` are of
  sources keyed by the store's key, or by the `source=` type.
- **`+state:contribution=<kind>[,into=F]`** on a struct generates its
  `Update(f F, prev T) F`, `Equal` and `Covers`, `F` being the struct itself
  unless `into=` names it. A type with its own `Covers` keeps it:
  - `sum`: each field, a number, adds to `F`'s field of its name, converting
    to its type; it covers once it adds anything. A sum into a number is a
    `state.Sum`.
  - `value` (no options): sets the field to the struct; it covers once it
    isn't the zero value. A value of another type is a `state.Value`.
  - `latest` (`into=`, `by=` and `tiebreak=` required, `count=` optional): the
    newest sample by `by` (a `time.Time` or an ordered type), then `tiebreak`,
    kept until one at least as new replaces it; `count=` names `F`'s integer
    field that counts contributions, at 0 of which `F` is zero.

## Handles

```go
hold, refused, ok := holds.Reserve(source, keys, value, ttl, nil, admit) // admitted under the target store's lock
defer hold.Release()                                                      // unless the write it was for succeeds
store.Feed(key, obj)                                                      // a plain store's object, fed by its one writer
```

What a consumer decided and is still doing is either a hold or a plain store's
object, and each has a handle, a type its one writer holds over the
`*state.Holds` or `*Store` it writes. A controller without the handle can't
write it.

- **A decision other decisions count, or that a reader admits against, is a
  hold** on a field of the entry it's about: a self-derived field its object
  covers, or a held-only field nothing else sets. Its `admit` checks, under the
  target's lock, what the decision depends on, such as a value it was computed
  from still being held, so of two writers deciding from the same read only
  one holds: a compare-and-swap. See [Holds](#holds).
- **A record nothing admits against is a held-only field of the entry it's
  about** (a `+state:holds` field no `DerivedField` writes), which its handle
  `Set`s and `Release`s through the field's `Holds`, so it goes with the entry,
  and an object recreated under the name never reads its predecessor's. A
  writer `Set`s values that read no other field, or is the field's one writer
  per key: values with different writers, or that a writer writes apart, go in
  different fields. A record whose writers read-modify-write it concurrently
  reads it with its version and writes it with `SetAt`, with no mutex and no
  subscriber.
- **A write for an entry the store doesn't hold writes nothing**, since a
  decision about an object the store doesn't hold would outlive it: a hold's
  `admit` refuses it, and its handle skips it or returns `NotFound`.

## Holds

A hold is a provisional contribution a field's `Holds` count for a source in
place of its real one, for a decision whose object will record it, such as an
object about to be created against a limit, so a decision counts what is
already on its way. Each source's record in the `DerivedField` that writes the
field is a slot: its real record and an optional hold. The field counts the
hold while there is one, and the real record otherwise, so the field moves from
one to the other in one commit: never both, never neither. Admission and the
handoff happen under the target store's one lock.

- **`holds.Reserve(source, keys, value, ttl, replacing, admit) (hold, refused,
  ok)`** holds `value(real, exists)` as `source`'s contribution to every one of
  `keys`, all or none: one key for a field whose `DerivedField` is keyed by
  one, a set for one keyed by a set. `admit(key, e)` sees each key's entry with
  the hold counted in `e.Derived`: the source's current contribution and what
  `replacing` contribute, each credited once, taken out, and `value` put in. A
  refusal holds nothing, leaves a hold the source had as it was, and returns
  the key that refused. `admit` reads the entry's object too, under the lock;
  it's pure, cheap and never blocks. `ReserveEach(sources, keys, value, ttl,
  replacing, admit)` reserves for each source an iterator yields, under one
  hold of the lock, until one is refused, for a decision for several objects at
  once.
- **A source is named before its object exists.** Choose the name on the
  client, in the shape `generateName` gives, so the hold is for the source it
  will be; a create that returns `AlreadyExists` releases its holds and fails.
- **`Contribution.Covers(provisional)`** says whether a real record counts what
  the hold counted, so the commit that counts it ends the hold. The shared
  contributions cover once the real one contributes anything: a `Sum` that
  isn't zero, a `Value` that isn't the zero `V`, a `Resources` that isn't
  empty, a `Keyed` that sets its key. A held field's type is its contribution, so one whose holds need
  more has its own `Covers`. A real record that doesn't cover the hold changes
  nothing the field counts.
- **A real record counts what its hold counted, as soon as it can,** so the
  commit that counts the object ends the hold: an object about to launch
  counts the capacity its hold held, computed from its own entry, before its
  status reports one.
- **A source whose real record already covers `value`** is counted already, so
  `Reserve` holds nothing and succeeds with an empty `Hold`. So does a
  `Reserve` or `Set` of no keys, which holds on none. Either ends a hold the
  source had.
- **A `Reserve` for a source that holds replaces its hold**, all or none, as
  one move of the field. One that holds what the hold holds, to the same keys,
  only moves its expiry, and writes and notifies nothing. The hold it replaced
  is ended, so its stale `Release` does nothing. A `Set` over what `Reserve`
  holds, or a `Reserve` over what `Set` holds, binds as its own write does,
  whatever the two hold.
- **Every hold ends**, at the first of: its source's real record covering it;
  `Release`, for a write that definitely failed (an ambiguous failure leaves it
  to expire); its TTL on the store's clock, a deadline in the store's expiry
  heap, counted by `OnExpire`, an option of the `DerivedField` that writes the
  field; the source object it's for going, or another UID replacing it, the
  object being the one the source held at `Reserve`, or the first to appear for
  a source that didn't exist yet; and a target entry's object going, which ends
  the hold on that key, and the hold once it holds no key. A TTL that isn't
  positive never expires, nor does any hold once its store closes.
  `Release` is
  idempotent, and safe on a nil or empty `Hold`.
- **A store expires holds on its clock** (`state.WithClock`): one timer per
  store fires at the head of its expiry heap. An expiry ends the hold and
  notifies the entry. A hold that ends or is replaced drops its deadline, and
  `Close` stops the timer.
- **A suite steps its fake clock to expire holds.** The timer fires through the
  clock's `AfterFunc`, which a fake clock runs in the `Step` that passes it, so
  once `Step` returns, the holds due have expired and their notifications have
  run. A fake clock runs an `AfterFunc` under its own lock, so nothing calls the
  clock under a store's lock, and the timer re-arms at the next deadline after
  it fires on a goroutine: a spec that steps past one deadline and then another
  waits for the clock to hold the re-armed timer before the second `Step`.
- **A held-only field has one lifetime: values that end at different times go
  in different fields**, such as a back-off level held until it's reset, and
  its window, held until its end.
- **A field a decision admits against counts holds; a reader of what exists
  reads it without them.** A status writer, or a controller that acts on
  existing objects, reads the held field `WithoutHolds()` and wakes on a
  `Source` narrowed to it, which fires when either value moves. No field
  duplicates a held one without holds.
- **A hold travels with its work**: every path that drops the work before its
  write releases it.
- **Fields an `admit` reads share an entry.** Fields share a store only when a
  reader, an `admit` above all, needs them consistent.
- **All-or-nothing across keys is one `Reserve`.** Holds in different stores
  are reserved one store at a time, and a refusal releases what the others
  hold.

## Reading

```go
e, ok := nodes.Get(name)        // an Entry; the object is the store's own, read-only
e.Derived.Usage                 // fields derived about it, shared
for _, p := range pods.List() { // the store's own objects, read-only
    ...
}
node := e.Object.DeepCopy()     // a copy to change and write
```

- **A `Reader` returns entries.** `Get(key, opts...)` returns the `Entry` and
  whether it exists; `List(opts...)` returns every entry that exists, as an
  `iter.Seq2` of key and entry.
- **Every read returns the store's own object**, which every reader shares,
  `Derived` included: a caller never changes it, and changes a `DeepCopy`
  instead, such as one it writes through the client. A read never copies.
- **`state.WithoutHolds()` is the one read option**: it reads the fields
  without what's held, each held field as its sources' real records alone make
  it, as though no hold were, such as a published usage that counts only what
  exists. It's the one read of a field without its holds, so no field
  duplicates a held one without holds. Each entry keeps its fields without
  holds beside `Derived`, set apart from the commit that holds something, or
  moves a real record a hold counts in place of, until the one that brings them
  together, so such a read takes no lock and is of the entry's own moment. A
  `Get`, a `List` and an Index's `List` take it, and nothing else: matching a
  field is an [Index](#index)'s `List`.
- **A `List` is collected with the helpers**, a Reader's or an Index's alike,
  keeping its order: `Objects(seq)`, its objects, and
  `Where(seq, keep)`, the lazy sequence of the entries `keep` keeps, so the
  objects of the running pods bound to a Node are
  `Objects(Where(ByNode.List(pods, name), running))`. A spec reads keys and
  `Derived` fields with `statetest.Keys` and `statetest.DerivedOf`.
- **A read takes one lookup per store per object.** A value aggregated across
  objects is a derived field.
- **Readers tolerate lag between stores.** An object and the fields derived
  from other stores may be from different moments, and converge.
- **An object a read returns is read-only.** It's the informer's own
  object, as is an object a `Value` join carries onto another entry. Writing
  one, even through the client, writes the cache: `Create`, `Update`, `Patch`,
  `Status().Patch` and a `Delete` that leaves the object in storage decode the
  server's response into the object they're passed. statelint's `readonly`
  reports a client write of one, and any other write through one. Write a `DeepCopy`, and read conditions with
  `StatusConditions(status.WithObservedOnly())`.
- **Read an object that has a store through its `Reader`, and write it
  through the client.** A controller that reads through Readers takes a
  client of `client.Writer` and `client.StatusClient`.

## Reacting

A controller wakes on a store's source, narrowed to the fields it acts on:

```go
// terminating is what the termination controller acts on of a Node's entry.
//
// +state:equal
type terminating struct {
	Deleting bool
	Pods     int
}

controllerruntime.NewControllerManagedBy(m).
	Named("node.termination").
	WatchesRawSource(nodes.Source(state.SubsetOf(nodes.Reader, func(_ string, e NodeEntry) terminating {
		if e.Object.DeletionTimestamp.IsZero() {
			return terminating{}
		}
		return terminating{Deleting: true, Pods: e.Derived.Usage.Pods}
	}))).
	Complete(c)
```

- **Wake on what you read.** A controller narrows its `Source` to the fields
  it reads, with a `SubsetOf` that picks them out of the entry, never the whole
  entry, and reads them as it wakes on them: a reader of a held field without
  its holds reads `Get(key, state.WithoutHolds())`.
- **`Source(subset)`** enqueues every key the store holds, then each key that
  appears, disappears, or whose subset of `Old` and of `New` differ, by the
  subset's `Equal`, read as the entry counts its holds or as it is without
  them: a subset of a held field fires when its held value or its unheld value
  moves, such as a hold's object being created, which leaves the held count as
  it was and raises the unheld one. The subset is the store's own, or `Source`
  panics, so a controller's wake and a `DerivedField` can share one. A subset's
  value is a comparable scalar or a `+state:equal` type, whose `Equal` state-gen
  generates. The subset runs twice on every change, and twice more on one of an
  entry whose fields without holds differ from its `Derived` before or after
  it. `Source(nil)` enqueues every change, of either.
- **A `Source` waits for its store to sync.** Its `WaitForSync` returns once
  the store is `Synced`, so a controller watching it never acts on partial
  fields; controller-runtime bounds the wait with its `CacheSyncTimeout`,
  which a store meets, since its sources sync once they apply their first List.
- **A controller reconciles the key of the store it wakes on.** When it acts
  on several objects that belong together, it wakes on the store whose entry
  carries them.
- **A store keyed by name or `types.NamespacedName` names its requests.** One
  keyed by anything else, such as a synthetic cluster-wide key, is a source
  only under `Wake`.
- **`state.Wake(count, sources...)`** folds every change of its sources, each
  a store's `Source` or another `Wake`, into one empty request, for a
  controller that reconciles the whole cluster at once. `count`, if it isn't
  nil, is called for each change before it's enqueued, for a controller that
  skips work while nothing it wakes on changed. A `Wake` waits for every
  source it folds to sync.
- **Metrics are built at scrape time, not reconciled.** A metrics controller
  registers a collector whose collect reads its stores on each scrape, and
  never polls; a duration
  is observed once by the first reconcile that sees it end, woken by a
  `Source` narrowed to what ends it, and measured from the object's own
  timestamps, so a reconcile that coalesces changes observes what one per
  change would. What it has seen of the object is held on the object's entry,
  in a held-only field.
- **`RequeueAfter` is for wall-clock deadlines only,** such as a TTL or a
  timeout, marked `//statelint:deadline <reason>`. A controller reacting to
  state wakes through a source. A controller that must poll something no store
  holds marks it `//statelint:poll <what it polls>`.
- **A controller never subscribes**, since `Source` is the only way to follow
  a store. Work a change triggers runs in a controller that watches a source,
  and a `Source` that must enqueue other keys than the store's takes a
  `mapTo`, `store.Source(subset, mapTo)`, which enqueues the requests `mapTo`
  returns for each request, once the store's lock is released; a `Wake` can't
  fold it.
  A controller woken by several stores watches each one's source; the
  workqueue folds a request more than one enqueues.

## Startup

1. **The consumer builds one `Gate` and its stores once,** with their
   indexes, `DerivedField`s and handles, over the overlay client, whatever its
   feature gates: a store a gate turns off is never started, holds nothing,
   and its `DerivedField`s count nothing. Each object store takes
   `g` as `NewObjectStore`'s argument, and joins the gate as it's built; a
   `NewStore` joins it `WithGate(g)`, and one built with a `DerivedField` from
   a store that joined joins it too. The gate waits on them in the
   order they were built, so there's no list of stores to keep. It names a
   store after its type, or `WithName(kind)` for a type that doesn't say its
   kind, such as an interface or a type named `Object`.
2. **`g.RegisterHydrators` adds each object store that joined to the
   manager, once,** as a runnable, so there's no list of stores to add.
3. **What fills the state from outside the stores' sources joins the gate
   with a hook,** `g.Await(name, pending)`, where `pending` returns what of
   `name` it still waits on, or `""` once hydrated: a feed's first pass, such as a PVC driver feed's first List, or
   a source that isn't an informer. The feeds are registered with
   `g.RegisterHydrators`, which the gate doesn't hold, since it waits on them.
4. **Every controller that reads the state is registered with
   `g.Register`,** which holds each runnable's `Start` until the gate opens:
   every store that joined is `Synced` and every hook is hydrated. Each
   runnable keeps its leader-election group, and neither a controller nor a
   hydrator warms up, since a warmup waits for sources that are stores, which
   a standby never starts. There's one gate for every controller, which opens
   once. Hydration is bounded by the manager's `CacheSyncTimeout`, as an
   informer's sync is: the gate fails the manager, naming what it waits on,
   once the state hasn't hydrated within it, so a replica that can't hydrate
   fails its rollout. Meanwhile it logs `waiting-on` and `elapsed` whenever
   what it waits on changes, and every 10s, and `stores-synced-after` once it
   opens. `g.Hydrated()` is the one-way signal a metric reads.
5. **A controller's `Register`** declares its sources, each a store's `Source`
   or a `Wake` of them, claims the `Holds` of each field it writes, building
   its handle over them, and passes its policy to any builder of the
   consumer's that needs one, which builds its field once: a second call
   panics. Its workers also wait on its sources' `WaitForSync`, which the gate
   has already met.
6. **The consumer closes the gate once the manager's `Start` returns:**
   `g.Close()` closes every store that joined it, so every store stops
   following the overlay, and every expiry timer stops.

```go
g := state.NewGate()
pods := state.NewObjectStore[types.NamespacedName, *corev1.Pod, PodFields](podSource, g)
nodes := state.NewObjectStore[string, *corev1.Node, NodeFields](nodeSource, g, state.WithDerived(nodeUsage))
g.Await("PVC drivers", pvcFeed.Pending)
_ = g.RegisterHydrators(ctx, m, pvcFeed) // adds pods and nodes to m
_ = g.Register(ctx, m, controllers...)
defer g.Close()
```

- **An unbounded condition is waited on in `Reconcile`, and woken on.** A
  condition that may never hold, such as "nothing is launching", is checked in
  the reconcile, which returns without a `RequeueAfter` and wakes on a `Source`
  narrowed to the derived field that tells it, held or unheld as the reconcile
  reads it, which moves once the field holds the change; a wake on the source
  store can come before it does.
- **Every kind a store follows reads through the overlay.** The consumer
  overlays each kind on the client it builds its stores over, then reads each
  kind's newest versions through it.

## Lint

`state/lint` checks the rules that hold for any consumer, outside the state
package, an analyzer each in `lint.Analyzers`, which `lint.Analyzer`
(`statelint`) runs together and `lint.Main`, which `state/lint/cmd` runs, runs
as a multichecker does (`-<rule>=false` turns one off), then `derived`'s check
of every package's derived fields, which a consumer's own command runs by
calling `lint.Main` with its analyzers and the package's. Each rule is one
invariant, and checks it however it can be broken. An object a store holds is
the `Object` of an entry a `Get` or `List` of a store, `Reader` or `Index`
returned, whatever its options, of an entry a function was passed or a struct
field holds, or a local holding one. A consumer whose own package hands out a
store's objects, such as a wrapper of its stores, names what else holds one in
a `lint.Shared` (an expression that is one, a call that returns them, a `Set*`
method that writes none), which `lint.AnalyzersWith` and `lint.AnalyzerWith`
follow in `readonly` too.

- `readonly`: what a store holds is written only by its owner, tests
  included:
  - a client write of an object a store holds, which overwrites the informer
    cache's object with the server's response: write a `DeepCopy`;
  - `StatusConditions()` without options on one, which writes it: pass
    `status.WithObservedOnly()`;
  - any other write through one, which changes it for every reader, and for
    every other spec: an assignment or `++`/`--` to a part of it
    (`e.Object.Spec.X = v`), a map element store, `delete` or `clear` of a map
    it holds (`e.Object.Labels[k] = v`), a slice element store, a
    pointer-receiver `Set*` method of it (`SetConditions`, `SetLabels`), a
    `Set*` on its `StatusConditions(...)`, or controllerutil's `AddFinalizer`
    or `RemoveFinalizer` of it. The write may be through a local, which is what
    its last assignment before the write, by position, holds, or through a
    pointer to a part of it (`p := &e.Object.Spec`); a local copy of a struct
    shares its maps, slices and pointers but not its own fields. A write of a
    `DeepCopy` isn't one. It misses a write through a struct field a store's
    object was stored on, a slice or map element a held object was put in, a
    func it was passed to (any function but controllerutil's two, and any
    method but `Set*`), an `append` whose result isn't assigned back, which can
    still write the store's backing array, and an object a local was reassigned
    on another branch than the write's;
  - an assignment to an entry's `Derived` or a part of it, even of a copy
    (`e.Derived`, `e.Derived.X`, `p.Derived.X` through a pointer to the entry,
    or through a local defined as `&e.Derived` or `&e.Derived.X`): only
    `DerivedField`s, and the holds on them, write `Derived`.
- `derived`: a derived value is exactly a function of its source, and
  something reads it:
  - outside tests, a `DerivedFieldOf`'s or `DeriveFromSelf`'s `key` or
    contribution that calls `Get`, `List` or `Keys` of a store, `Reader` or
    `Index`: nothing recomputes it when that store changes, so a `DerivedField`
    from the store carries what it needs onto the source's own entry. It
    resolves a func literal, a function the package declares, or a variable
    defined as one, and doesn't follow calls out of them;
  - a `SubsetOf` whose value isn't a `+state:equal` (or
    `+state:contribution`) type, and a hand-written `Equal` of one: a
    `SubsetOf`'s value compares by the `Equal` state-gen writes, since one that
    misses a field misses wakes. A value of a type parameter, which the
    instantiation picks, and one of the state package's types are exempt;
  - a `Contribution` type without a `statetest.ExpectContribution` test of its
    laws in the package that declares it, the state package included: a
    package that only uses one owes no test of it, nor one whose `Update`
    state-gen wrote, which its golden tests check;
  - outside tests, a store built `WithDerived`, assigned to a variable or
    field of the package, read only as a source (`Source`, `Synced`, `Close`,
    a Subset a `Source` takes): wake on the source store's narrowed `Source`
    instead;
  - through `lint.UnreadFields` of every package's `lint.FieldReads`, the
    analyzer's result, a field of a `+state:derived` struct without a reader:
    a read outside tests that's outside a `Source`'s subset or `mapTo` and a
    `Wake`'s count, and is no `DerivedField`'s input (its source, subset, key
    or contribution), or is an input of a field that has one, followed through
    any chain of them, a cycle having none. Delete such a field with the
    `DerivedField` that computes it: waking on what it's derived from is
    `Source`'s job. A read is in the function or func literal it's written in,
    which runs as what calls it, or takes it, does, followed through
    parameters, variables, fields, results and `SubsetOf`s, across packages; a
    function nothing in the program calls, such as a `Reconcile`, a
    collector's `Collect` or a func a library takes, is a reader, and a test's
    call makes none. It doesn't see a call through an interface or through a
    func stored where it doesn't follow: a function called only so is a
    reader, but one also called from a source runs only as a source. A read of
    a whole `Derived`, and a generated file's read, reads no field.
- `holds`: outside tests, a `Reserve*` call returning holds (a `*state.Hold`,
  a slice of them, or a struct holding one), such as a `Holds`' `Reserve` or
  `ReserveEach`, from which a path reaches a return, or the call again around
  a loop, without the holds being released, returned, stored on a field or
  passed on. It's a flow check on the function's SSA, and approximate: the
  holds are followed through locals, conversions, slicing and indexing; any
  call they're passed to, `append` among them, takes them over; a branch on
  whether there are none (`c == nil`, `len(c) == 0`) holds none on its empty
  side; a branch on how many there are, such as a loop over them, counts as
  handling them; a path that panics drops nothing. So it misses holds dropped
  inside a loop that handles only some of them, or by whatever they're passed
  to, and it can't see that a refusal means nothing was granted: such a path
  releases what it was given all the same. Whether a read gates a `Reserve`
  whose `admit` doesn't check it again isn't checked.
- `wakes`: outside tests, a `RequeueAfter` in a package that depends on the
  state package, directly or through a package it imports, such as one of the
  consumer's typed aliases of its stores, unless the line carries
  `//statelint:deadline <reason>` or `//statelint:poll <what it polls>`: a
  controller that reads stores wakes on their sources.
- `gate`: the state is wired through a `Gate`, so nothing reads it before it's
  hydrated, outside tests:
  - a call of the `Register(context.Context, manager.Manager) error` of
    operatorpkg's `controller.Controller`, or of a type of a package that
    depends on the state package, but in such a `Register` method itself,
    which passes on the manager, and with it the gate, it was given: register
    a controller with `Gate.Register`, and a hydrator with
    `Gate.RegisterHydrators`. It misses a controller built and registered
    without a `Register` method, such as a builder's `Complete` on the manager
    itself;
  - a manager's `Add` of a store: `Gate.RegisterHydrators` adds the stores
    that joined the gate;
  - a call of another package's builder, a function marked
    `//statelint:builder` that builds a store, a `DerivedField` or an index by
    a controller's policy, anywhere but a `Register`, another builder, or a
    function marked `//statelint:wiring`, which builds the state once where the
    operator is wired; and an exported function that calls a state builder, or
    a builder of its own package, but is marked neither, nor is a `Register`,
    nor calls another package's builder outside a `Register`, which is
    reported instead: such a function, a controller's constructor say, builds
    what its `Register` should.

The rules that name a consumer's layout, such as where its stores may be built
and who may write them, are the consumer's own lint.

## Adding state

1. Find the source: an API object (an object store), a Go type a feed reports
   or a key alone (a `NewStore` store), or another store's entries (a
   `DerivedField` onto an entry).
2. Put the fields on the entry of the object they describe, and comment each
   with what it holds, which store feeds it, and when a source stops counting.
3. Pick the shared contribution for each field (`state.Sum`, `state.Value` for
   a join, `state.Resources`, `state.Keyed`), or generate one with
   `+state:contribution`. For values one contribution computes together, keep
   them one struct field and write a contribution type over it whose `Update`
   writes each of its fields through a shared one, correct on a zero receiver,
   and, for maps, `Equal`; a custom fold only where none fits, saying why.
4. Mark the `Derived` struct `+state:derived` (and a held field `+state:holds`,
   with `source=<KeyType>` for holds of another store's sources) for
   state-gen, make each field's `DerivedFieldOf` or `DeriveFromSelf` on its
   own, of the subset its key and contribution read, naming the field it writes
   by its handle (`Fields.X`), build it in with `WithDerived`, and check a contribution type's
   laws with `statetest`.
5. Read it through its store's `Reader`.

## Testing

Tests are Ginkgo specs, one `RunSpecs` suite per package.

- **The state package's primitive specs and benchmarks drive stores through
  `statetest.Objects`**, fake informers filled with `Put` and `Remove` under a
  real overlay client: `Objects.Source(obj)` for one store, and
  `Objects.Client(kinds...)` as the client a consumer builds its stores over.
  `NewUnsyncedObjects` reports unsynced until `SetSynced`, for sources that
  never sync. A stale read that commits late, which no informer produces, is a
  primitive spec's direct commit of the stale object ("ObjectStore should keep
  the newer version when an older read commits late").
- **A consumer's suites run against an API server, its cache and the
  overlay**, as the manager does, and write through the API server, as a third
  party; they use `statetest.Objects` only for what the API server can't
  produce, such as a stale version arriving late, a UID kept across a
  recreation, or sources that never sync, and for benchmarks.
- **What follows from a write settles asynchronously**: derived fields,
  indexes, counts, wakes and the ends of holds. A spec asserts it with
  `Eventually(func(g Gomega) {...}).Should(Succeed())` or
  `Eventually(...).Should(matcher)`. Every `Eventually` asserts. `Eventually`
  polls real time and never steps a fake clock, so a spec that needs time to
  pass steps the clock before the `Eventually`.
- **Production code carries no test-only hooks**: no interface, setter or
  method exists only so a spec can swap or fail a dependency.
- Drive an object store through its source, then assert on the target's `Get`,
  as `store_test.go` does.
- Cover moving between keys ("DerivedField should move contributions between
  keys"), an older version arriving after a newer one ("ObjectStore should keep
  the newer version when an older read commits late"), the dispatch
  ("DerivedField should dispatch Update, removing with the zero contribution"),
  and `Derived`
  waiting for its object ("ObjectStore should hold Derived for a key until its
  object arrives").
- Check a field against a recount of its sources after many concurrent changes,
  as "DerivedField should converge under concurrent changes" does.
- Check each contribution's laws with `statetest.ExpectContribution(GinkgoT(), ...)`.
- Check a closed store follows nothing and waits on no clock ("Close should
  stop following the source, the DerivedFields into the store and its timers,
  and leave its entries"; "Close should drop every subscriber, so a
  DerivedField from it into another store stops updating").
- Test a held-only field as the "Hold Set" specs do, such as "Hold Set should
  expire at its TTL, notifying the target's subscribers", and a `NewStore`
  store as "Store should hold an entry while it's fed or contributed to" does.
- Test reads as "Reader should return the store's own object from every
  read" does.
- Start a source on a workqueue and assert on what it queues, as "Store Source
  should enqueue only keys that appear, disappear, or whose narrowed fields
  change" does, or follow it with `statetest.Notified`.
- Test holds as `hold_test.go` does: race reservers that create and delete
  objects against a recount of what objects and live holds count, and check
  that what the field counts stays within the limit and counts each source
  once. Collect a goroutine's failures and assert on them after it joins; a
  Gomega failure inside a goroutine holding a lock can hang the spec.
