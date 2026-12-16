# State

The state package, `github.com/awslabs/operatorpkg/state`, keeps a cluster's
objects in stores. A store is a map from a key to an entry, and an entry
describes one object:

```go
type Entry[O, D, N any] struct {
    Object  O // what the entry is about
    Derived D // fields computed from other stores, and the permits among them
    Notes   N // records about the object no rebuild reproduces; struct{} for a store without notes
}
```

| | Object | Derived | Notes |
|---|---|---|---|
| What | an API object, or a Go type the consumer defines | values computed from other stores, such as the pod requests on a Node; and the permits of decisions still in flight on them, such as a node marked for deletion | records about the object that no rebuild from the objects reproduces, such as a NodePool's drift back-off |
| Written by | the informer and the overlay; a feed; nothing, for an entry of a key alone | the `Deriver`s built into the store, and the permits its `Issuer`s issue (`Issue`, `IssueEach`) | the notes its `Notetaker`s write (`Jot`), one `Notetaker` a field |
| Consistency | an entry reads as one version | each field may lag the object and other stores, and converges; each has a version that moves when a commit changes it | each field is as its last `Jot` left it, until its `Until` passes or the entry's object goes |

A decision that completes with one write, such as a taint, is a fact: it's
written to the object, and the overlay serves it as soon as the write returns.
A decision that takes a while to come true, and that other decisions count
meanwhile, is a permit: a provisional contribution in `Derived`, in place of the
one its object will make, which the object's real contribution replaces once it
isn't zero. See [Permits and notes](#permits-and-notes). A record about an
object that nothing real reproduces is a note, in a note field of the entry's
`Notes`, or the object of a plain `NewStore` store fed by its one writer. See
[Handles](#handles).

A Deriver's value is a function of the stores' facts: rebuilding the store from its objects gives the same value. A value that fails this is a permit or a note.
`Derived` holds what a rebuild reproduces, and the permits; notes live on
`Entry.Notes`.

The package knows no object kinds: outside its `_test` files, it and its
subpackages import no kind's API types, such as `k8s.io/api/core/v1`. Its
examples, here and in its godoc, use Pods, Nodes and PVCs as illustrations
only.

## Layout

- **`state`** holds the primitives: `Entry`, `Store` and `Reader`
  (`NewObjectStore`, `NewSourceStore` of a `Source`, `NewStore` and their options), the `Deriver`s
  (`DeriverOf`, `SelfDeriverOf`, `Contribution`) of a `Subset`
  (`SubsetOf`, `ObjectSubset`, or the source's `Reader` for the whole entry),
  the field
  handles and versions (`DerivedField` and `PermitField`, the `Field` each
  embeds, and its `VersionOf`; and `NoteField`, which is no `Field`), the shared contributions `Sum`, `Value`, `Resources` and `Keyed`
  (of a persistent `Map`), the index descriptors (`IndexOn`, `LabelIndexOn`),
  the selectors (`GenericSelector`), the writers of permits and notes
  (`Issuer`, `Permit`, `Notetaker`, and their options `OnExpire`,
  `InvalidatedBy`, `Since` and `Until`), the sources `Reader.Source` and `WakeSource`, the startup gate (`Gate`,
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
| object store | `NewObjectStore[K, S, D, N](from, g, opts...)`, joining the gate `g` (nil panics), with `WithFilter(func(S) bool)`, `WithClock(clk)`, `WithIndex(idx)`, `WithDeriver(df)`, `WithIssuer(iss)` and `WithNotetaker(n)` | the newest version of each object of kind `S` that `from` holds, keyed by its name for a `string` `K`, and by its namespaced name for a `types.NamespacedName` `K`; any other `K` panics | `from`: the overlay client's `*overlay.Source` for the kind, or nil for a kind the client doesn't overlay, which holds nothing and is synced; in a spec or a benchmark, `statetest.Objects`' |
| source store | `NewSourceStore[K, O, D, N](src, g, opts...)`, joining the gate `g` (nil panics), with `WithClock(clk)`, `WithEqual(func(a, b O) bool)`, `WithIndex(idx)`, `WithDeriver(df)`, `WithIssuer(iss)` and `WithNotetaker(n)` | the newest version of each object a `Source[K, O]` holds, such as a cloud provider's catalog, applied on the notifying goroutine; an `O` that's a `client.Object` panics | `src` alone: `Get`, `Keys`, `Subscribe`, `HasSynced`, read until it first syncs. `*overlay.Source` is a `Source[types.NamespacedName, client.Object]`, but an API object's store is an object store, which orders its versions by UID and resourceVersion |
| store | `NewStore[K, O, D, N](opts...)`, with `WithClock(clk)`, `WithEqual(func(a, b O) bool)`, `WithIndex(idx)`, `WithDeriver(df)`, `WithIssuer(iss)` and `WithNotetaker(n)` | a Go type a feed reports, or the zero `O` for an entry that exists only by its contributions | `Feed`, and the `Deriver`s, `Issuer`s and `Notetaker`s built into it, whose contributions, permits and notes among them, keep an entry |

- **A store is complete once built.** Its indexes (`WithIndex`),
  `Deriver`s (`WithDeriver`) and writers (`WithIssuer`, `WithNotetaker`) are
  built in with it, indexes first and writers last, so nothing attaches later or
  is backfilled. An index or a `Deriver` holds no state, so it can be built into
  many stores, into each once; an `Issuer` or a `Notetaker` is attached to one
  store. See [Permits and notes](#permits-and-notes).
- **An entry exists while it has an object, or, in a `NewStore` store, a
  contribution.** An object store's entry drops when the informer deletes the
  object, or a new UID replaces it under the same name. A `NewStore` store's
  entry exists while a feed reports its object or a `Deriver`, a permit or a
  note contributes to it, and drops once neither does. An entry of a key alone,
  such as a synthetic cluster-wide entry, has the zero object, so its store's
  `O` is `struct{}` and its readers read its key.
- **Permits and notes drop with their target entry.** A new object under an
  old name starts with none. See [Permits and notes](#permits-and-notes).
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
- **A store holds every object of its kind.** A `Deriver`'s zero key does
  the filtering. `WithFilter` is for a kind whose readers would all have to
  filter, or whose objects cost memory to hold, measured first.
- **An object store is a manager runnable.** `Start` waits for its source to
  sync, then applies every key the source holds. A store whose source has
  synced when it's built applies them then. A source store is one too, the
  same way. `Start` of a `NewStore` store panics: it has no source.
- **A source store applies a `Source`'s newest version of a key on the
  goroutine that notified it,** as an object store does, reading `Get`
  without its lock and again after each commit until what it read is what it
  committed, so of two concurrent applies of one key the last commit is from
  the newest read. A write that returns once its source has notified it
  returns once the store holds it, and every `Deriver` from the store has run:
  read-your-writes for the goroutine that wrote the source. An object equal to
  the one held, by `WithEqual` or `reflect.DeepEqual`, keeps the held one and
  notifies no one. `Feed` of a source store panics: its source feeds it.
- **A feed upserts one entry with `Feed(key, obj)`.** `Feed` with the zero
  object drops the object, and the entry with it unless something contributes
  to it. An object equal to the one held, by `WithEqual`'s func or else
  `reflect.DeepEqual`, writes and notifies nothing: an `O` whose values
  reflection mustn't walk, such as one that caches its own `String`, takes
  `WithEqual`. `Feed` of an object store panics: its source feeds it.
- **`Reader`** is a store's read-only handle: `Get`, `List`, `Synced` and
  `Source`, a controller's one way to follow a store. A consumer exports
  Readers. See [Reading](#reading) and [Reacting](#reacting).
- **`Synced`** is true once an object or source store's source has synced and it has
  applied every key the source held then, and every `Deriver` built into a
  store has applied its source. A `NewStore` store no `Deriver` writes is
  synced from the start.
- **`Source` is the only way to follow a store.** A store notifies each change,
  `Change{Key, Old, New, Existed, Exists}`, once its lock is released, to what
  follows it inside the state package: the `Deriver`s from it and each
  `Source` a controller starts. The subscription under them is unexported. A
  controller wakes on a `Source`, and a record about an object is a note
  field of its entry's `Notes` (a `NoteField` its one `Notetaker` writes), which goes
  with the entry, so nothing drops it: a writer that merges into one under
  concurrent writers jots a contribution whose `Update` folds it in, under the
  store's lock. A spec
  outside the state package that counts or checks a store's changes follows its
  `Source` with `statetest.Notified` and reads the entry each request names, or
  a `WakeSource` of it for a store keyed by neither a name nor a
  `types.NamespacedName`.
- **`Close`** stops what keeps a store current or holds a timer on it, and
  everything that follows it: an object store stops following its source, each
  `Deriver` built into the store stops following its source, after which
  the permits and notes against it don't expire, and the store's expiry timer
  stops. It
  drops every subscriber, so each `Deriver` from the store and each
  `Source` a controller started sees no change from it again, wherever it was
  built, and a `Source` started on a closed store sees none. The entries stay
  as they were. It's idempotent. The consumer closes every store it built once
  its manager stops.
- **Only a change of a key's entry makes the `Deriver`s from a store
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
  It takes `state.WithoutPermits()`, as a Reader's `List` does, and returns the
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
- **`Derived`**: the `Deriver`s built into the store and the permits its
  `Issuer`s issue, and nothing else. A field is written by Derivers, or by
  Derivers plus one Issuer: what a rebuild of the store from its objects
  reproduces, and the permits of decisions in flight.
- **`Notes`**: the notes its `Notetaker`s write, one `Notetaker` a field, and
  nothing else: no `Deriver` or `Issuer` names a note field.

The store checks the writers as it's built.

Data read with I/O lives in its own store, keyed by its own object, and drops
with that object: such as a PVC's resolved driver in a `NewStore` store a
controller feeds (`Feed`, and `Feed` of the zero object once the PVC is gone),
with the I/O outside the store. A `Deriver` carries it to the stores that
use it.

## Deriver

`state.DeriverOf(source, key, contribution, field)`
returns a `*Deriver` that keeps one field of a store's `Derived` fields up
to date from the subsets of another store's entries: each source entry
contributes `contribution(k, t)`, of its subset `t`, to `field` in the
`Derived` fields of each key `key(k, t)` returns in the store
`state.WithDeriver(df)` builds it into, whose key and object types `field`
names. `field` is the field's generated handle, a `state.DerivedField` or a
`state.PermitField` (each a `state.FieldHandle[K, O, D, N, F]`):
`Fields.Pods`. A `state.NoteField` is no `FieldHandle`, so no `DeriverOf`
takes one: a note field is its `Notetaker`'s alone. `source` is the part of the
source entry the key and contribution read (see [Subsets](#subsets)):
`state.ObjectSubset(store)` for the object alone, a `SubsetOf` for less, and
the store's `Reader` itself for the whole
entry. `state.SelfDeriverOf(subset, key, contribution, field)` is the
same of the store it's built into, of what its `subset`, a `func(K, Entry) T`,
picks out of its entries. A `Deriver` takes no options. A Deriver's value is a
function of the stores' facts: rebuilding the store from its objects gives the
same value.

**One field per `Deriver`.** `field` names one top-level field of the
`Derived` fields, never the fields themselves nor a field nested in another,
as a handle can only: each field has its own `Deriver`, so each
recomputes, compares and ends permits on its own, and one that reads only the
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
Both are required, and that's all a contribution is. A permit field's
contribution keeps one more rule: a source contributes the zero `C` until it
counts what its permit stood in for. See [Permits and notes](#permits-and-notes).

**`key` returns one key or a set of keys** (`state.KeysOf`): a `func(K1, T)
K2`, a `func(K1, T) []K2`, whose keys count once each however often it returns
them, or a `func(K1, T) GenericSelector[K2]` (see
[GenericSelector](#genericselector)). A single key is a set of one, and the
zero key the empty set.

**A `Deriver` dispatches every change to `Update`:**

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

**A `Deriver` whose key and contribution read only the source's object is
of `state.ObjectSubset(store)`**, such as a Node's labels: it recomputes only
when the object changes, so a change of the entry's `Derived`, such as a pod
binding to the Node, costs a comparison. The source's object type is
comparable, as a pointer to an API object is.

**A `Deriver` whose key or contribution reads the entry's `Derived` fields
is of the store's `Reader`**, the whole entry, which a `Deriver`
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
Node's usage, reading the sizes of the PVCs they mount, which a `Deriver`
of the PVCs carries onto each pod's own entry:

```go
type podSubset struct {                                    // what the key and the contribution read of a pod
	Node  string
	Sizes state.Map[types.NamespacedName, volumeSize]    // carried by the PVCs' Deriver onto the pod
}
func (p podSubset) Equal(o podSubset) bool { return p.Node == o.Node && p.Sizes.Equal(o.Sizes, volumeSize.Equal) }

pods := state.SubsetOf(podStore.Reader, func(_ types.NamespacedName, e PodEntry) podSubset { ... })
volumes := state.DeriverOf(pods,
	func(_ types.NamespacedName, p podSubset) string { return p.Node }, // key, of the source subset
	func(_ types.NamespacedName, p podSubset) volumeUsage {             // contribution, of the source subset
		var u volumeUsage
		for _, size := range p.Sizes.All() {
			u.size += int64(size)
		}
		return u
	},
	Fields.Usage)
nodes := state.NewObjectStore[string, *corev1.Node, NodeDerived](from, g, state.WithDeriver(volumes))
```

- **`key(k, subset)` and `contribution(k, subset)` see only the source
  subset**: `key` is a `state.KeysOf`, one key, a set or a `GenericSelector`.
  Everything the `Deriver` commits follows from the subset.
- **A subset that reads a `Derived` field reads it as it is**, `e.Derived.X`,
  which a `+state:equal` struct compares by the field's own rule: a persistent
  `Map` by identity, so a write of the entry's other fields compares a word.
- **A subset reads no other store.** What a source needs of another store's
  entries a `Deriver` of that store carries onto the source's own entry,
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
  a source the target keeps a slot for, a real record, a permit or a note, so a commit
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
  `Deriver` recomputes on every change and touch without comparing.
- **A permit is checked on each commit of its source**: a change that leaves
  its subset Equal moves no contribution, so it is skipped as any is, while its
  touch or redone commit skips the comparison and commits, and the permit ends
  on the commit whose real contribution isn't zero, which replaces it, or when
  its object goes. See
  [Permits and notes](#permits-and-notes).

### Versions

Every top-level `Derived` field has a version, which the store stamps on the
commit that changes it, whoever wrote it: a `Deriver`'s contribution, or a permit
issued or ended. Every write of a field goes through the store, so the version
is exact. Note fields are versioned apart, in a space of their own, which only
the state package reads: a `Jot` or a note's end moves its field's, and a
`Subset` or `Source` of the entry wakes on it as on any change.

- **A field's version moves exactly when a commit changes it.** A contribution
  `Equal` to the one before writes nothing, so it moves nothing; a commit that
  writes a field moves it only if the field's `equal` says it
  changed. A write of the entry's object, or of its other fields, leaves it. A
  `FieldAt` of a nested or promoted field panics: a field that needs a version
  is top-level.
- **A version never repeats within its store**, even across the entry going
  and coming back: the store's one counter gives each object it applies, and
  each field a commit changes, the next. A field no commit has changed reads
  version 0.
- **A field is named by a package-level handle of its kind**, of the store of
  `K` and `O` whose `Derived` fields are a `D` and `Notes` an `N`, which
  state-gen emits in a `+state:derived` struct's `Fields`: a
  `state.DerivedField[K, O, D, N, F]` (`DerivedFieldAt[K, O, N](slot, name,
  ptr, equal)`, `equal` from the `+state:equal` rules rather than reflection)
  for a field only `Deriver`s write; a `state.PermitField[KS, K, O, D, N, F]`
  (`PermitFieldAt[KS, K, O, N]`), compared with `F`'s own `Equal`, for a
  `+state:permits` field; and a `state.NoteField[K, O, D, N, F, C]`
  (`NoteFieldAt[K, O, D, C](slot, name, ptr, equal)`, whose `ptr` picks the
  field out of an `N`) for a `+state:notes` field of the kind's Notes struct,
  whose `Jot`s take a `C`. Each constructor names the store's types its `ptr`
  doesn't infer. A `DerivedField` and a `PermitField` embed a
  `state.Field[K, O, D, N, F]` (`FieldAt`), the base a reader of any kind
  names; a `NoteField` is no `Field`, and has no `VersionOf`. It's the one way to name a field: a `DeriverOf` or `SelfDeriverOf`
  takes a `DerivedField` or a `PermitField`, `IssuerOf` a `PermitField` and
  `NotetakerOf` a `NoteField`. Read a Derived field from `e.Derived`, and a note
  field from `e.Notes`.
- **Read a version with `Fields.X.VersionOf(e)`**, the method of the `Field`
  the handle embeds, which allocates nothing.
- **The versions live beside `Derived` and `Notes`, in the entry**, an
  unexported slice indexed by each field's slot, shared and never changed as
  `Derived` is, so a read of one is an index, and a commit that changes one
  copies the slice. A store's `Derived` and note fields have slot spaces of their
  own: state-gen numbers each struct's fields from 0. A slot is per type, not per
  store: its handle supplies it.

### GenericSelector

A **GenericSelector** is a source's reference to target entries resolved
through the target store's indexes, for a relation decided by a predicate
rather than by a key, such as a DaemonSet's Nodes. `Containing` and
`MatchingLabels` make one, and there is no other kind: its methods are the
package's own. A `Deriver`'s key may return one,
`func(K1, T) GenericSelector[K2]`; a nil selector contributes nothing. A key or
a key set stays the fast path, with no registry.

- **A selector registers on terms**, each one value of one index of the
  target store: a `Containing` on its value, a `MatchingLabels` on its labels'
  keys and values and on every value of each index its filter `Reads`.
- **The selector resolves at commit**, under the target's lock, and the
  `Deriver` registers the source on its terms. A source whose selector
  stays equal keeps its keys; one that changes resolves anew, and its old and
  new keys are dispatched as a set key's are.
- **A target write that moves an entry into or out of a term** re-checks the
  written key alone for each source registered on it, O(1) per source, in the
  same commit as the write, so a new target is counted the moment it's stored.
- **A write builds the terms of only the indexes a selector registers on.** The
  store counts the terms its selector `Deriver`s register, by index, so a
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
- **A permit follows its source's selector**: a source edit or a target write
  that changes what a permitted source resolves to moves the permit from the
  keys it leaves to those it joins, without admitting it again. A permit for a
  source not yet in its store keeps the keys `Issue` was given until the source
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
  `state.Sum[int]{N: 1}`, into a cluster-wide count: `state.One` is that
  contribution, of any key and subset, and `state.OneIf(flag)` is the count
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
  consumer's.

### Writing a contribution

- **A contribution to one field is a shared contribution** and needs no type
  of its own.
- **A contribution to a struct field is a named type over its struct**, which
  its `Deriver`'s `field` names. Its `Update` writes each field of the
  struct through a shared contribution: `f.Pods = p.pods.Update(f.Pods,
  prev.pods)`, so its zero value removes `prev` part by part. It
  stays small, since a `Deriver` keeps one per source in a map, which
  holds a record over 128 bytes in an allocation of its own: keep flags, and
  turn them into a `state.OneIf` as you write them.
- **A standard contribution is generated**: state-gen writes the methods of a
  struct marked `+state:contribution=sum|value|latest`. A permit field, whose
  type is its own contribution, is a generated `sum` or `value` struct, since
  a shared contribution's `Update` folds into another type. A note field's
  contribution is its own type, a `state.Value` of it, or the type its
  `contribution=` names, which folds a `Jot` in (see [Handles](#handles)).
- **A custom fold is kept only where neither fits**, with the reason in its
  comment.
- **`Update` is correct on a zero receiver.** A contribution carries only its
  value; the `Deriver`'s `key` supplies the key it counts at. Whatever
  `Update` needs to take `prev`'s part out stays in the contribution's value
  and is read from `prev`, never from the receiver or the `Deriver`'s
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
- **A join is a `Deriver` of a `Value` onto an entry**, such as a Node,
  with its usage, onto the entry of the object its owner reference names.
- **Every derived field has a reader.** A field with no reader is deleted with
  its `Deriver`. A `Deriver` computes a field a reader reads; waking
  a controller on part of an entry is a narrowed `Source`'s job, which wakes on
  a permit field's value with and without permits alike, so no field duplicates
  a permit field without permits to be woken on.

### Keeping values pure

`key`, `contribution` and `field` run on whatever goroutine changed the source,
with no request behind them.

- **They read the source subset**, and configuration captured at
  construction.
- **A value that depends on another store's entries** reads them from its own
  entry, where a `Deriver` from that store, keyed by a selector that
  resolves to the sources that read it, carries them: a pod's volume usage
  reads its PVCs' drivers from its own `Derived`, which a `Deriver` from
  the PVC store carries to the pods whose mounted claims contain each PVC
  (`Containing`), one hop before the pod's usage reaches its Node. Each field's
  `Equal` stops a change that moves nothing it reads from writing it. A value
  that reads what another store contributes to its own entry needs nothing
  more: the other store's change reaches it as a change of its entry.
- **A note's contribution's `Update` and an `InvalidatedBy` sub are pure
  too**: they run under the store's lock on what they're given, and read no
  store and no clock. A time a note needs is a field of its contribution,
  read before the `Jot`.
- **A key that depends on another store's entries** is a `GenericSelector`,
  which the commit resolves under the target's lock, and a target write that
  moves a term it registered re-checks, in the same commit.

## state-gen

`state/cmd/state-gen` runs `gen.Generate` on the packages it's given and writes
`zz_generated.state.go` in each, from the `+state:` markers in type doc
comments (and `+state:permits` or `+state:notes` on a field). Its bytes depend only on the
package's source and its dependencies', so a verify step can diff a rerun.
`state/gen/testdata/golden` shows each marker; `state/gen/testdata/errors` each
error.

- **A run reads another package's markers, never its generated file.** A field
  of a type marked in another package, `+state:equal` or
  `+state:contribution`, compares by its generated `Equal`, and a permit or
  note field of one's `+state:contribution` into itself is its own `Contribution`, whether
  that package is in the same run or a dependency whose generated file is
  missing or stale. So one run of many packages writes what a run of each
  writes, in any order.

- **`+state:equal`** on a struct generates its `Equal`, field by field,
  cheapest comparisons first: `==` for comparable fields, a field's own
  `Equal`, or a collection's elements by theirs.
- **`+state:derived:key=K,object=O[,store=Name][,notes=Notes]`** on a
  `Derived` struct generates the aliases of its store's types, `Entry`,
  `Reader` and `Store`, and its `Fields`, a handle per field by slot: a
  `state.DerivedField` (`DerivedFieldAt`), compared as `+state:equal` compares,
  for a field with no writer marker. `store=` is needed only in a package of
  more than one, and prefixes the names (`NodeEntry`, `NodeFields`). `notes=`
  names the kind's Notes struct, in the same package, whose fields' handles
  follow the Derived struct's in `Fields`, at slots of their own from 0; a kind
  without one has `struct{}` Notes.
- **`+state:permits[,source=<KeyType>]`** on a field of a `+state:derived`
  struct, whose type is its own `state.Contribution`, makes its handle in
  `Fields` a `state.PermitField` (`PermitFieldAt`), of sources keyed by the
  store's key, or by the `source=` type.
- **`+state:notes[,contribution=<Type>]`** on each field of a Notes struct
  makes its handle a `state.NoteField` (`NoteFieldAt`) whose `Jot`s take the
  `contribution=` type, a `state.Contribution` of the field's type, such as a
  failure that folds into a back-off, whose `Equal` may be the one
  `+state:equal` generates; or else the field's type, if it's its own
  `state.Contribution`; or else a `state.Value` of it, which replaces it. A
  note has no source: it's about its own entry. A Notes struct's every field
  is a note, and a `+state:notes` on a field of a `+state:derived` struct is an
  error: its fields are what a rebuild reproduces.
- **`+state:contribution=<kind>[,into=F]`** on a struct generates its
  `Update(f F, prev T) F` and `Equal`, `F` being the struct itself unless
  `into=` names it:
  - `sum`: each field, a number, adds to `F`'s field of its name, converting
    to its type. A sum into a number is a `state.Sum`.
  - `value` (no options): sets the field to the struct. A value of another
    type is a `state.Value`.
  - `latest` (`into=`, `by=` and `tiebreak=` required, `count=` optional): the
    newest sample by `by` (a `time.Time` or an ordered type), then `tiebreak`,
    kept until one at least as new replaces it; `count=` names `F`'s integer
    field that counts contributions, at 0 of which `F` is zero.

## Handles

```go
permit, refused, ok := issuer.Issue(source, keys, value, nil, admit, state.Until(clk.Now().Add(ttl))) // admitted under the store's lock
defer permit.Surrender()                                                                            // unless the write it was for succeeds
next, ok := notetaker.Jot(key, c, state.Until(deadline))                                            // a note on key's entry, ended with its object
store.Feed(key, obj)                                                                                // a plain store's object, fed by its one writer
```

What a consumer decided and is still doing is a permit, a note or a plain
store's object, and each has a handle, a type its one writer holds over the
`*state.Issuer`, `*state.Notetaker` or `*Store` it writes. A controller without
the handle can't write it.

- **A decision other decisions count, or that a reader admits against, and
  that the object it's for will record, is a permit** on a field of the entry
  it's about, which the object's real contribution replaces. Its `admit` checks,
  under the target's lock, what the decision depends on, such as a value it was
  computed from still being held, so of two writers deciding from the same read
  only one is issued a permit: a compare-and-swap. See
  [Permits and notes](#permits-and-notes).
- **A record about an object that nothing real reproduces is a note in a note
  field of the object's own entry** (a `+state:notes` field of its Notes), which
  its handle `Jot`s through the field's `Notetaker`, so it goes with the entry,
  and an object recreated under the name never reads its predecessor's. A note
  has no source and no receipt. Values with different lifetimes or writers go in
  different fields; one field has one `Notetaker`. A record that concurrent
  writers merge into, such as a ring of outcomes, is a contribution whose
  `Update` folds each `Jot` in under the store's lock: no read-modify-write
  loop, no mutex. A decision that must not land on a moved entry is jotted
  `Since` the entry it was decided on, which a `Notetaker` built
  `InvalidatedBy` what moves it compares.
- **A write for an entry the store doesn't hold writes nothing**, since a
  decision about an object the store doesn't hold would outlive it: an `Issue`'s
  `admit` refuses it, a `Jot` refuses it always, and its handle skips it or
  returns `NotFound`.

## Permits and notes

A permit is a provisional contribution a field's `Issuer` counts for a source
in place of its real one, for a decision whose object will record it, such as
an object about to be created against a limit, so a decision counts what is
already on its way, until the real one replaces it. A note is a value a field's
`Notetaker` writes on an entry, such as a back-off level, until its `Until`,
a `Jot` of the zero contribution, or its object ends it. A Deriver's value is a
function of the stores' facts: rebuilding the store from its objects gives the
same value. A value that fails this is a permit or a note.

Each source's record in the `Deriver` that writes a permit field is a slot: its
real record and an optional permit, keyed by the source. The field counts the
permit while there is one, and the real record otherwise, so the field moves
from one to the other in one commit: never both, never neither. A note field has
no `Deriver`: its `Notetaker` folds each `Jot` into the field in `Entry.Notes`
with the contribution's `Update`. Admission, the handoff and each fold happen
under the target store's one lock.

- **Each writer is attached as its store is built.** `state.IssuerOf(Fields.X,
  opts...)` returns the `*state.Issuer` of a `PermitField`, and
  `state.NotetakerOf(Fields.X, opts...)` the `*state.Notetaker` of a
  `NoteField`; the store's builder takes them with `state.WithIssuer(iss)` and
  `state.WithNotetaker(n)`, after its `Deriver`s, and hands them to the
  controllers that write through them. Each is attached to one store: a second
  store panics, and an `Issuer` or `Notetaker` used before it's attached panics
  naming `WithIssuer` or `WithNotetaker`. `OnExpire(fn)` is the one
  `IssuerOption`, and `InvalidatedBy(sub)` the one `NotetakerOption`.
- **A Derived field is written by Derivers, or by Derivers plus one Issuer;
  a Notes field by one Notetaker.** The store checks it as it's built, and
  panics on a second `Issuer` or `Notetaker` of a field. A permit field needs a
  `Deriver` of its real contributions: the first, in construction order, from a
  source keyed by its `KS` contributing an `F`, whose real contributions replace
  the permits and whose source objects they bind to by UID; without one the
  build panics. A note field has no `Deriver`, and no `DeriverOf` takes a
  `NoteField`. A note is about its own entry: it ends once the entry's object
  goes or another UID replaces it.
- **`issuer.Issue(source, keys, value, replacing, admit, opts...) (permit,
  refused, ok)`** counts `value(real, exists)` as `source`'s contribution to
  every one of `keys`, all or none: one key for a field whose `Deriver` is
  keyed by one, a set for one keyed by a set. `admit(key, e)` sees each key's
  entry with the permit counted in `e.Derived`: the source's current
  contribution and what `replacing` contribute, each credited once, taken out,
  and `value` put in. A refusal issues nothing, leaves a permit the source had
  as it was, and returns the key that refused. `admit` reads the entry's object
  too, under the lock; it's pure, cheap and never blocks. `opts` is at most an
  `Until(deadline)`; `Since` panics. `IssueEach(sources, keys, value,
  replacing, admit, opts...)` issues for each source an iterator yields, under
  one hold of the lock, until one is refused, for a decision for several
  objects at once. There is no revoke by source: a permit ends by its receipt,
  its real contribution, its `Until` or its object.
- **A source is named before its object exists.** Choose the name on the
  client, in the shape `generateName` gives, so the permit is for the source it
  will be; a create that returns `AlreadyExists` surrenders its permits and
  fails.
- **A source's real contribution replaces its permit as soon as it isn't the
  zero `F`**, whatever it counts: the commit drops the permit by its source key
  and counts the real contribution. There's no coverage to compute, so a permit
  field's contribution keeps one rule: **a source contributes the zero `F`
  until it counts what its permit stood in for**, such as a NodeClaim's usage
  of its NodePool's limits, nothing until it has launched, or a node's count
  toward a disruption budget, nothing until its deletion mark reaches the
  store. A count that's known before then, such as a NodePool's node count, is
  a Derived field of its own beside the permit field. A source that counts
  something too early ends its permit too early.
- **A real record counts what its permit counted, as soon as it can,** so the
  commit that counts the object ends the permit: an object about to launch
  counts the capacity it was permitted, computed from its own entry, before its
  status reports one. Until then the permit lingers, up to its `Until`, or its
  object going.
- **A source whose real record isn't zero** is counted already, so `Issue`
  issues nothing and succeeds with an empty `Permit`. So does an `Issue` of no
  keys. Either ends a permit the source had.
- **An `Issue` for a source that has a permit replaces it**, all or none, as
  one move of the field. One of what the permit counts, to the same keys, only
  moves its expiry to its `Until`, and writes and notifies nothing. The permit
  it replaced is ended, so its stale `Surrender` does nothing.
- **Every permit ends**, at the first of: its source's real record replacing
  it; `Surrender`, for a write that definitely failed (an ambiguous failure
  leaves it to expire); its `Until` on the store's clock, a deadline in the
  store's expiry heap, counted by its `Issuer`'s `OnExpire`; the source object
  it's for going, or another UID replacing it, the object being the one the
  source held at `Issue`, or the first to appear for a source that didn't exist
  yet; and a target entry's object going, which ends the permit on that key,
  and the permit once it's on no key. An `Issue` without `Until` never expires,
  nor does any permit once its store closes. `Surrender` is idempotent, and safe
  on a nil or empty `Permit`.
- **`notetaker.Jot(key, c, opts...) (field, ok)`** folds `c` into the note
  field of `key`'s entry, `c.Update(field, prev)` with the field as it is and
  the previous `Jot`'s contribution, and returns the field it wrote. A
  contribution that replaces is a `state.Value`; one that merges, such as a
  first-wins timestamp, a capped back-off level or a ring of outcomes, is a
  type of its own whose `Update` keeps what it should of `field`. The zero `C`
  ends the note: what its `Update` returns is written, and the note keeps no
  deadline. `Update` is pure: it reads no store and no clock, so a time it
  needs is a field of the contribution, read before the `Jot`. A `Jot` that
  leaves the field equal notifies nothing, though it moves the deadline.
- **A `Jot` refuses, returning the zero field and false,** when the store
  doesn't hold `key`'s object, and, for a `Notetaker` built
  `InvalidatedBy(sub)`, when `sub` of the entry differs from `sub` of the
  `Since(read)` entry the caller decided on: a compare-and-swap on what
  invalidates the note, such as the NodeClaim's UID and deletion for a
  nomination, without a version or a retry. A `Notetaker` built `InvalidatedBy`
  takes `Since` on every `Jot`, and one built without takes none: either
  mismatch panics, and the lint reports it. `sub` is pure, as `Update` is.
- **`Until(deadline)` is a permit's or a note's one lifetime**, a deadline on
  the store's clock: the caller computes it, `clk.Now().Add(d)`. Without it,
  neither expires. A later `Jot` or `Issue` moves it. A note past its deadline
  ends at its expiry, which notifies its entry, and a `Get` or `List` reads it
  as ended from its deadline on, before the expiry runs; a permit alike: a read
  leaves it out of its field from its deadline on, by the same mechanism, and
  `WithoutPermits` never counts it.
- **A store expires permits and notes on its clock** (`state.WithClock`): one
  timer per store fires at the head of its expiry heap. An expiry ends the
  permit or note and notifies the entry. One that ends or is replaced drops its
  deadline, and `Close` stops the timer. `Get` and `List` read the clock, to
  hide a note or a permit past its deadline, so never read a store under a lock a fake
  clock's `AfterFunc` takes, such as in an `admit`.
- **A suite steps its fake clock to expire them.** The timer fires through the
  clock's `AfterFunc`, which a fake clock runs in the `Step` that passes it, so
  once `Step` returns, the permits and notes due have expired and their
  notifications have run. A fake clock runs an `AfterFunc` under its own lock,
  so nothing calls the clock under a store's lock, and the timer re-arms at the
  next deadline after it fires on a goroutine: a spec that steps past one
  deadline and then another waits for the clock to hold the re-armed timer
  before the second `Step`.
- **A note field has one lifetime: values that end at different times go in
  different fields**, or in one field whose readers compare a deadline it holds
  with now, such as a back-off level and the end of its window.
- **A field a decision admits against counts permits; a reader of what exists
  reads it without them.** A status writer, or a controller that acts on
  existing objects, reads the permit field `WithoutPermits()` and wakes on a
  `Source` narrowed to it, which fires when either value moves. No field
  duplicates a permit field without permits. A note is a record of its own, in
  `Notes`, which `WithoutPermits()` leaves as it is: a note field has no copy
  without permits.
- **A permit travels with its work**: every path that drops the work before
  its write surrenders it.
- **Fields an `admit` reads share an entry.** Fields share a store only when a
  reader, an `admit` above all, needs them consistent.
- **All-or-nothing across keys is one `Issue`.** Permits in different stores
  are issued one store at a time, and a refusal surrenders what the others
  were issued.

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
- **`state.WithoutPermits()` is the one read option**: it reads the fields
  without their permits, each permit field as its sources' real records alone
  make it, as though no permit were, such as a published usage that counts only
  what exists, and `Notes` as they are, since nothing real replaces a note.
  It's the one read of a field without its permits, so no field
  duplicates a permit field without them. Each entry keeps its fields without
  permits beside `Derived`, set apart from the commit that issues a permit, or
  moves a real record a permit counts in place of, until the one that brings
  them together, so such a read takes no lock and is of the entry's own moment.
  Only permit fields pay for the copy: a note writes `Notes` alone. A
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
  entry, and reads them as it wakes on them: a reader of a permit field without
  its permits reads `Get(key, state.WithoutPermits())`.
- **`Source(subset)`** enqueues every key the store holds, then each key that
  appears, disappears, or whose subset of `Old` and of `New` differ, by the
  subset's `Equal`, read as the entry counts its permits or as it is without
  them: a subset of a permit field fires when its value with or without permits
  moves, such as a permitted object being created, which leaves the count with
  permits as it was and raises the one without. The subset is the store's own, or `Source`
  panics, so a controller's wake and a `Deriver` can share one. A subset's
  value is a comparable scalar or a `+state:equal` type, whose `Equal` state-gen
  generates. The subset runs twice on every change, and twice more on one of an
  entry whose fields without permits differ from its `Derived` before or after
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
  only under `WakeSource`.
- **`state.WakeSource(count, sources...)`** folds every change of its sources, each
  a store's `Source` or another `WakeSource`, into one empty request, for a
  controller that reconciles the whole cluster at once. `count`, if it isn't
  nil, is called for each change before it's enqueued, for a controller that
  skips work while nothing it wakes on changed. A `WakeSource` waits for every
  source it folds to sync.
- **Metrics are built at scrape time, not reconciled.** A metrics controller
  registers a collector whose collect reads its stores on each scrape, and
  never polls; a duration
  is observed once by the first reconcile that sees it end, woken by a
  `Source` narrowed to what ends it, and measured from the object's own
  timestamps, so a reconcile that coalesces changes observes what one per
  change would. What it has seen of the object is a note on the object's
  entry, in a note field of its `Notes`.
- **`RequeueAfter` is for wall-clock deadlines only,** such as a TTL or a
  timeout, marked `//statelint:deadline <reason>`. A controller reacting to
  state wakes through a source. A controller that must poll something no store
  holds marks it `//statelint:poll <what it polls>`.
- **A controller never subscribes**, since `Source` is the only way to follow
  a store. Work a change triggers runs in a controller that watches a source,
  and a `Source` that must enqueue other keys than the store's takes a
  `mapTo`, `store.Source(subset, mapTo)`, which enqueues the requests `mapTo`
  returns for each request, once the store's lock is released; a `WakeSource` can't
  fold it.
  A controller woken by several stores watches each one's source; the
  workqueue folds a request more than one enqueues.

## Startup

1. **The consumer builds one `Gate` and its stores once,** with their
   indexes, `Deriver`s, `Issuer`s, `Notetaker`s and handles, over the
   overlay client, whatever its
   feature gates: a store a gate turns off is never started, holds nothing,
   and its `Deriver`s count nothing. Each object store takes
   `g` as `NewObjectStore`'s argument, and joins the gate as it's built; a
   `NewStore` joins it `WithGate(g)`, and one built with a `Deriver` from
   a store that joined joins it too. The gate waits on them in the
   order they were built, so there's no list of stores to keep. It names a
   store after its type, or `WithName(kind)` for a type that doesn't say its
   kind, such as an interface or a type named `Object`.
2. **`g.RegisterHydrators` adds each object or source store that joined to the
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
   or a `WakeSource` of them, takes the `Issuer`s and `Notetaker`s of the fields
   it writes from where the consumer built its stores, building its handle over
   them, and passes its policy to any builder of the
   consumer's that needs one, which builds its field once: a second call
   panics. Its workers also wait on its sources' `WaitForSync`, which the gate
   has already met.
6. **The consumer closes the gate once the manager's `Start` returns:**
   `g.Close()` closes every store that joined it, so every store stops
   following the overlay, and every expiry timer stops.

```go
g := state.NewGate()
pods := state.NewObjectStore[types.NamespacedName, *corev1.Pod, PodFields](podSource, g)
nodes := state.NewObjectStore[string, *corev1.Node, NodeFields](nodeSource, g, state.WithDeriver(nodeUsage))
g.Await("PVC drivers", pvcFeed.Pending)
_ = g.RegisterHydrators(ctx, m, pvcFeed) // adds pods and nodes to m
_ = g.Register(ctx, m, controllers...)
defer g.Close()
```

- **An unbounded condition is waited on in `Reconcile`, and woken on.** A
  condition that may never hold, such as "nothing is launching", is checked in
  the reconcile, which returns without a `RequeueAfter` and wakes on a `Source`
  narrowed to the derived field that tells it, with or without permits as the
  reconcile reads it, which moves once the field holds the change; a wake on the source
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
  - an assignment to an entry's `Derived` or `Notes` or a part of either, even
    of a copy (`e.Derived`, `e.Derived.X`, `p.Derived.X` through a pointer to
    the entry, or through a local defined as `&e.Derived` or `&e.Derived.X`,
    and the same of `e.Notes`): only `Deriver`s, and the permits on their
    fields, write `Derived`, and only `Notetaker`s write `Notes`.
- `derived`: a derived value is exactly a function of its source, and
  something reads it:
  - outside tests, a `DeriverOf`'s or `SelfDeriverOf`'s `key` or
    contribution that calls `Get`, `List` or `Keys` of a store, `Reader` or
    `Index`: nothing recomputes it when that store changes, so a `Deriver`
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
    state-gen wrote, which its golden tests check, nor a note's contribution,
    the `C` of a `NoteField` the package names and of nothing else, which no
    `Deriver` folds;
  - outside tests, a note's contribution's `Update`, and an `InvalidatedBy`'s
    sub, that reads a store (`Get`, `List`, `Keys`) or the clock (`time.Now`,
    `time.Since`, `time.Until`, or any `Now` method): each runs under the
    store's lock;
  - outside tests, a store built `WithDeriver`, assigned to a variable or
    field of the package, read only as a source (`Source`, `Synced`, `Close`,
    a Subset a `Source` takes): wake on the source store's narrowed `Source`
    instead;
  - through `lint.UnreadFields` of every package's `lint.FieldReads`, the
    analyzer's result, a field of a `+state:derived` struct without a reader:
    a read outside tests that's outside a `Source`'s subset or `mapTo` and a
    `WakeSource`'s count, and is no `Deriver`'s input (its source, subset, key
    or contribution), or is an input of a field that has one, followed through
    any chain of them, a cycle having none. Delete such a field with the
    `Deriver` that computes it: waking on what it's derived from is
    `Source`'s job. A read is in the function or func literal it's written in,
    which runs as what calls it, or takes it, does, followed through
    parameters, variables, fields, results and `SubsetOf`s, across packages; a
    function nothing in the program calls, such as a `Reconcile`, a
    collector's `Collect` or a func a library takes, is a reader, and a test's
    call makes none. It doesn't see a call through an interface or through a
    func stored where it doesn't follow: a function called only so is a
    reader, but one also called from a source runs only as a source. A read of
    a whole `Derived`, and a generated file's read, reads no field.
- `writers`: a field has one kind of writer, Derivers only; Derivers plus one
  Issuer; or one Notetaker, which the store's builder checks as it attaches
  each `Issuer` and `Notetaker`; and, outside tests, the permits an `Issue*`
  call returns aren't lost: an `Issue*` call returning permits (a
  `*state.Permit`, a slice of them, or a struct holding one), such as an
  `Issuer`'s `Issue` or `IssueEach`, from which a path reaches a return, or the
  call again around a loop, without the permits being surrendered, returned,
  stored on a field or passed on, is reported. It's a flow check on the
  function's SSA, and approximate: the permits are followed through locals,
  conversions, slicing and indexing; any call they're passed to, `append` among
  them, takes them over; a branch on whether there are none (`c == nil`,
  `len(c) == 0`) has none on its empty side; a branch on how many there are,
  such as a loop over them, counts as handling them; a path that panics drops
  nothing. So it misses permits dropped inside a loop that handles only some of
  them, or by whatever they're passed to, and it can't see that a refusal means
  nothing was issued: such a path surrenders what it was given all the same.
  Whether a read gates an `Issue` whose `admit` doesn't check it again isn't
  checked. A store built with a `WithIssuer` or `WithNotetaker` is read by its
  writer, so `derived` doesn't report it as read only as a source. Outside
  tests, it also reports a second `NotetakerOf` of one note field in a
  package, and a `Jot` whose `Since` doesn't match its `Notetaker`: one
  without `Since` of a `Notetaker` built `InvalidatedBy`, or one with `Since` of
  one built without. It follows the `Notetaker` through the variable or field
  its `NotetakerOf` is assigned to, in any package, by a fact; a `NotetakerOf`
  or `Jot` whose options are spread isn't checked.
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
    `//statelint:builder` that builds a store, a `Deriver` or an index by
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

1. Find the source: an API object (an object store), a keyed set held
   outside the stores, such as a cloud provider's catalog, behind a `Source`
   (a source store), a Go type a feed reports or a key alone (a `NewStore`
   store), or another store's entries (a
   `Deriver` onto an entry).
2. Put the fields on the entry of the object they describe, and comment each
   with what it holds, which store feeds it, and when a source stops counting.
3. Pick the shared contribution for each field (`state.Sum`, `state.Value` for
   a join, `state.Resources`, `state.Keyed`), or generate one with
   `+state:contribution`. For values one contribution computes together, keep
   them one struct field and write a contribution type over it whose `Update`
   writes each of its fields through a shared one, correct on a zero receiver,
   and, for maps, `Equal`; a custom fold only where none fits, saying why.
4. Mark the `Derived` struct `+state:derived` (and a permit field
   `+state:permits`, with `source=<KeyType>` for the permits of another store's
   sources) for state-gen, and put each note in a field of the kind's Notes
   struct, marked `+state:notes[,contribution=<Type>]`, which the `Derived`
   struct's `notes=` names. Make each Derived field's `DeriverOf` or
   `SelfDeriverOf` on its own, of the subset its key and contribution read,
   naming the field it writes by its handle (`Fields.X`), build it in with
   `WithDeriver`, attach a permit field's `IssuerOf` with `WithIssuer` or a note
   field's `NotetakerOf`, `InvalidatedBy` what moves a decision it records,
   with `WithNotetaker` in the same builder, and check a contribution type's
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
  indexes, counts, wakes and the ends of permits and notes. A spec asserts it with
  `Eventually(func(g Gomega) {...}).Should(Succeed())` or
  `Eventually(...).Should(matcher)`. Every `Eventually` asserts. `Eventually`
  polls real time and never steps a fake clock, so a spec that needs time to
  pass steps the clock before the `Eventually`.
- **Production code carries no test-only hooks**: no interface, setter or
  method exists only so a spec can swap or fail a dependency.
- Drive an object store through its source, then assert on the target's `Get`,
  as `store_test.go` does.
- Cover moving between keys ("Deriver should move contributions between
  keys"), an older version arriving after a newer one ("ObjectStore should keep
  the newer version when an older read commits late"), the dispatch
  ("Deriver should dispatch Update, removing with the zero contribution"),
  and `Derived`
  waiting for its object ("ObjectStore should hold Derived for a key until its
  object arrives").
- Check a field against a recount of its sources after many concurrent changes,
  as "Deriver should converge under concurrent changes" does.
- Check each contribution's laws with `statetest.ExpectContribution(GinkgoT(), ...)`.
- Check a closed store follows nothing and waits on no clock ("Close should
  stop following the source, the Derivers into the store and its timers,
  and leave its entries"; "Close should drop every subscriber, so a
  Deriver from it into another store stops updating").
- Test a note field as the note specs of `provisional_test.go` and
  `writers_test.go` do, such as "Notetaker should expire a note at its Until
  on the store's clock, notifying, and never without one", and a
  `NewStore`
  store as "Store should hold an entry while it's fed or contributed to" does.
- Test reads as "Reader should return the store's own object from every
  read" does.
- Start a source on a workqueue and assert on what it queues, as "Store Source
  should enqueue only keys that appear, disappear, or whose narrowed fields
  change" does, or follow it with `statetest.Notified`.
- Test permits as `provisional_test.go` does: race issuers that create and
  delete objects against a recount of what objects and live permits count, and
  check
  that what the field counts stays within the limit and counts each source
  once. Collect a goroutine's failures and assert on them after it joins; a
  Gomega failure inside a goroutine holding a lock can hang the spec.
