int twice(int x);

extern "C" int answer(int x) {
    return twice(x);
}
