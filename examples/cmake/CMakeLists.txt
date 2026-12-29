cmake_minimum_required(VERSION 3.16)
project(ChickenDemo LANGUAGES C CXX)

set(DEMO_VALUE 21 CACHE STRING "Value to double")
configure_file(include/config.h.in generated/config.h @ONLY)

add_library(arithmetic STATIC src/double.c)
target_compile_definitions(arithmetic PRIVATE FACTOR=2)
target_include_directories(arithmetic PUBLIC include)

# The small generated-header unit is suitable for remote compilation even
# when expanding the platform's iostream headers exceeds the 2 MiB limit.
add_executable(demo src/main.cpp src/answer.cpp)
target_compile_features(demo PRIVATE cxx_std_20)
target_include_directories(demo PRIVATE "${CMAKE_CURRENT_BINARY_DIR}/generated")
target_link_libraries(demo PRIVATE arithmetic)
set_target_properties(demo PROPERTIES OUTPUT_NAME "chicken-example"
    RUNTIME_OUTPUT_DIRECTORY "${CMAKE_BINARY_DIR}/bin")
