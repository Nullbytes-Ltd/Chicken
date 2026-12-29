#include <numeric>
#include <vector>

int twice(int x) {
    const std::vector<int> values{x, x};
    return std::accumulate(values.begin(), values.end(), 0);
}
