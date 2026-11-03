# The Hashing Algorithm (FNV-1a)

How the SDK decides, for every user, whether they get the **new** or the **old** version.
Code: [`Bucket.java`](../src/main/java/io/github/siddhant71/featureflag/Bucket.java).

---

## 1. What it does

It turns **flag + user** into a **number from 0 to 99**.

```
Bucket.of("upi-autopay", "ravi123")  → 11   (always 11)
Bucket.of("upi-autopay", "rahul123") → 35   (always 35)
```

Then:

- number **below** the percentage → **new**
- otherwise → **old**

At 25%: Ravi (11) gets new, Rahul (35) gets old.

**Why not just random?** With random, Ravi could see new on one click and old on the next.
With the hash, the same user **always** gets the same number. No memory, no database, just math (about 50 ns).

---

## 2. What is FNV?

- **FNV** = **Fowler–Noll–Vo**, the 3 people who made it (1991).
- It is a **simple, fast hash**: a recipe that turns text into a number.
- **FNV-1a** is the version we use: **XOR first, then multiply** (it mixes better than the older FNV-1).
- It is **not** for passwords or security. It is for **fast, even splitting**, which is exactly our use.

---

## 3. The two fixed numbers

| Name | Value | In hex | Job |
|---|---|---|---|
| `OFFSET` | 2166136261 | `0x811C9DC5` | the **starting number** |
| `PRIME` | 16777619 | `0x01000193` | the **mixer**, multiplied in after every letter |

Both are the official FNV numbers. Every FNV-1a in the world (and our Go code) uses the same two.

**Why `PRIME = 16777619`?**

- It equals **2²⁴ + 2⁸ + 147**. Multiplying by it is like shifting the bits up by 24 and by 8 and adding them back,
  so **one changed letter spreads across all 32 bits**.
- It is a **prime**, so patterns in the text don't line up and repeat. The inventors tested it for even spread.

**Why `OFFSET = 2166136261` and not 0?**

- Starting from 0, empty text and text made of zero-bytes would all hash to **0**.
- So a fixed, messy-looking start is used. The inventors made it by hashing Noll's signature
  `chongo <Landon Curt Noll> /\../\` with the original FNV-0 (which starts at 0).

**Why written as `0x...`?**

- `0x` means **hexadecimal** (base 16: 0–9, then A–F).
- Each hex digit is exactly **4 bits**, so 8 hex digits = **32 bits**, and the bit pattern is easy to see:
  ```
  0x 8    1    1    C    9    D    C    5
     1000 0001 0001 1100 1001 1101 1100 0101
  ```

---

## 4. What is UTF-8?

**UTF-8 is the standard way computers turn letters into bytes** (numbers 0–255).

| Text | Letters | UTF-8 bytes |
|---|---|---|
| `a` | 1 | 1 → `61` |
| `é` | 1 | 2 → `C3 A9` |
| `र` (Hindi) | 1 | 3 → `E0 A4 B0` |
| 😀 | 1 | 4 → `F0 9F 98 80` |

The hash runs over the **UTF-8 bytes**, because that is what Go does. Java must hash the **same bytes** to get the same answer.

---

## 5. The algorithm, step by step

1. **Join the text:** `flagKey + ":" + userId`, e.g. `"upi-autopay:ravi123"`.
   The `:` keeps `"ab" + "c"` and `"a" + "bc"` different (`"ab:c"` vs `"a:bc"`).
2. **Start:** `h = OFFSET` (2166136261).
3. **Go over the text one letter at a time.** For each letter:
   - **XOR** `h` with the letter → mix the letter in
   - **multiply** `h` by `PRIME` → scramble it
   - keep only **32 bits** → the extra part that doesn't fit just falls off
4. **If a letter is `>= 0x80` (128), switch path. Don't skip it.**
   Such a letter takes 2 or more bytes in UTF-8, so turn the **rest of the text** into UTF-8 bytes
   and do the same XOR + multiply on **each byte**.
5. **When all letters are done,** take the final `h`, divide by 100, keep the **remainder** → **0 to 99**.
   Use the **unsigned** remainder (see section 8).
6. **Use it:** below the percentage → new, else → old.

As a tiny recipe:

```
h = OFFSET
for each byte of  flagKey + ":" + userId :
    h = h XOR byte
    h = h × PRIME          (keep 32 bits)
answer = h mod 100         (unsigned)
```

---

## 6. Worked example by hand: flag `"a"`, user `"b"`

Text to hash: **`a:b`** (3 bytes: `a` = 97, `:` = 58, `b` = 98).

**Start**

```
h = 2166136261
```

**Letter `a` (97)**

```
XOR:       2166136261 XOR 97          = 2166136228
Multiply:  2166136228 × 16777619      = 36,342,608,335,481,132
Keep 32 bits (mod 4,294,967,296)      = 3826002220
```

**Letter `:` (58)**

```
XOR:       3826002220 XOR 58          = 3826002198
Multiply:  3826002198 × 16777619      = 64,191,207,171,206,562
Keep 32 bits                          = 354725282
```

**Letter `b` (98)**

```
XOR:       354725282 XOR 98           = 354725312
Multiply:  354725312 × 16777619       = 5,951,446,134,392,128
Keep 32 bits                          = 146638144
```

**Turn into 0–99**

```
146638144 mod 100 = 44
```

**`Bucket.of("a", "b") = 44`**, the same value as in the golden tables of both the Java and the Go tests.

**What XOR does:** it compares bits one by one. Same bits → 0, different bits → 1.
It "flips" the bits of `h` where the letter has a 1, so each letter changes `h` in its own way.

**Why the multiply matters:** XOR alone only changes the last few bits. The multiply spreads that small change over the whole number,
so `"ravi123"` and `"ravi124"` end up far apart.

---

## 7. The code, line by line

```java
private static final int OFFSET = 0x811C9DC5; // 2166136261
private static final int PRIME = 0x01000193;  // 16777619

public static int of(String flagKey, String userId) {
    int h = mix(OFFSET, flagKey);              // 1. scramble the flag name
    h = (h ^ ':') * PRIME;                     // 2. scramble the ":"
    h = mix(h, userId);                        // 3. scramble the user ID
    return Integer.remainderUnsigned(h, 100);  // 4. 0..99, read like Go's uint32
}

// Hashes the UTF-8 bytes of s.
private static int mix(int h, String s) {
    for (int i = 0; i < s.length(); i++) {
        char c = s.charAt(i);
        if (c >= 0x80) {                                     // special letter: 2+ bytes in UTF-8
            return mixBytes(h, s.substring(i).getBytes(StandardCharsets.UTF_8));
        }
        h = (h ^ c) * PRIME;                                 // normal letter: it IS its byte
    }
    return h;
}

private static int mixBytes(int h, byte[] b) {
    for (byte x : b) {
        h = (h ^ (x & 0xFF)) * PRIME;                        // & 0xFF: read the byte as 0..255
    }
    return h;
}
```

- **Keep 32 bits** happens by itself: a Java `int` is 32 bits, so the overflow just falls off (same in Go).
- **`mix`, fast path:** letters below 128 (a–z, A–Z, 0–9, `-`, `:`, `@`) are exactly **1 byte with the same value** in UTF-8,
  so they are hashed directly, with no extra memory.
- **`mix`, switch:** at the first letter `>= 128`, the rest of the text is turned into real UTF-8 bytes and handed to `mixBytes`.
- **`x & 0xFF`:** Java's `byte` is signed (-128..127), Go's is 0..255. `& 0xFF` turns -32 back into 224 (`E0`), so it matches Go.

---

## 8. The Java trap: negative numbers

Java's `int` can be negative; Go's `uint32` can't. The **bits are the same**, but Java reads the top bit as a minus sign.

| Flag : user | Go sees (`uint32`) | Java sees (`int`) | Java plain `% 100` | `remainderUnsigned` |
|---|---|---|---|---|
| upi-autopay : ravi123 | 3,145,464,311 | -1,149,502,985 | **-85** ✗ | **11** ✓ |
| upi-autopay : rahul123 | 3,866,764,135 | -428,203,161 | **-61** ✗ | **35** ✓ |
| dark-mode : ravi123 | 2,895,965,237 | -1,399,002,059 | **-59** ✗ | **37** ✓ |

`Integer.remainderUnsigned(h, 100)` tells Java: "read these bits like Go does". So Java and Go give the same answer.

Notice that **ravi123 is 11 for one flag and 37 for another**: the flag name is mixed in, so the same user is not always the first to get every new feature.

---

## 9. Why the flag name is mixed in

- If only the user counted, Ravi would get the **same number for every flag**.
- Then Ravi would be the guinea pig for **every** new feature: unfair and risky.
- With the flag name mixed in, each feature gets a **fresh mix** of users.

---

## 10. Raising the percentage never kicks anyone out

1. Ravi's number for a flag never changes (say 11).
2. At 5% → 11 < 5? No → old.
3. At 25% → 11 < 25? Yes → new.
4. At 50% → 11 < 50? Yes → still new.

So when the canary goes 1% → 5% → 25% → 50% → 100%, people who already have new **keep it**, and new people join.
Nobody flips back and forth.

---

## 11. Why it must match Go exactly

The same math runs in the Go platform (router, `/sdk/evaluate`). If Java said Ravi is 11 and Go said 54,
Ravi could see **new** on the website (Java app) but **old** in the phone app (`/sdk/evaluate`).

So there is a **golden table**: a list of flags + users with their expected numbers.

- Java checks it in `BucketTest.java`.
- Go checks the **same** table in `TestBucketGoldenValues` (`platform/internal/flags/flag_test.go`).
- If anyone changes the math in only one language, a test fails.

| Flag | User | Bucket |
|---|---|---|
| upi-autopay | rahul123 | 35 |
| upi-autopay | ravi123 | 11 |
| new-payment-2026-11-01 | u1 | 8 |
| new-payment-2026-11-01 | user-42 | 70 |
| dark-mode | *(empty)* | 19 |
| a | b | 44 |
| search-v2 | रवि | 62 |
| search-v2 | émile@example.com | 94 |
| cart-2026-11-01 | 9f8e7d6c5b4a | 59 |
| x | 0 | 21 |

---

## 12. Why this algorithm fits us

| Need | How FNV-1a gives it |
|---|---|
| Same user → same answer | pure math: no random, no clock, no memory |
| Users spread evenly | each bucket 0–99 gets about 1% of users (checked in `BucketTest`) |
| Fast | only XOR and multiply: about **50 ns** per check |
| Same in Go and Java | simple enough to copy exactly; the golden table proves it |
| Raising % never kicks anyone out | a user's number is fixed, and `<` only lets more people in |
